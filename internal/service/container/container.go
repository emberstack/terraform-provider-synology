// Package container holds Container Manager's resources, data sources and
// actions: projects, networks, registry entries, images, and the start, stop
// and restart of containers.
package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math/big"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"go.yaml.in/yaml/v3"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a project
// write, and for the status after a build, start or stop DSM answered.
const readBackBudget = 30 * time.Second

// buildingBudget bounds how long the provider waits for DSM to finish a
// build: one someone else started, which refuses every write, or one whose
// reply was lost.
const buildingBudget = 10 * time.Minute

const (
	kind = "Container Manager project"

	defaultCreateTimeout = 30 * time.Minute
	defaultUpdateTimeout = 30 * time.Minute
	defaultDeleteTimeout = 10 * time.Minute

	// The log tail a failed action shows.
	tailLines = 20
	tailWidth = 300
)

// sha256Hex is the hex SHA-256 of content.
func sha256Hex(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// up reports a status in which the project's containers are, or are being,
// started: the ones running = false stops.
func up(p dsmcontainer.Project) bool {
	return p.Status != nil && upStatus(*p.Status)
}

// upStatus is up for a status read from state.
func upStatus(status string) bool {
	return slices.Contains([]string{dsmcontainer.StatusRunning, dsmcontainer.StatusWarning, dsmcontainer.StatusBuilding}, status)
}

// renderSpec renders a spec to compose YAML: maps with sorted keys, indented
// by two spaces, integers without a fraction. It reports false while any part
// of the spec is unknown.
func renderSpec(spec basetypes.DynamicValue) (string, bool, error) {
	if spec.IsUnknown() || spec.IsUnderlyingValueUnknown() {
		return "", false, nil
	}

	v, known, err := plain(spec.UnderlyingValue())
	if err != nil || !known {
		return "", known, err
	}

	if _, ok := v.(map[string]any); !ok {
		return "", true, kit.Problemf("spec must be an object, such as { services = { ... } }.")
	}

	var buf bytes.Buffer

	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)

	// The encoder's error is not passed on: spec may hold credentials, and its
	// text is not the provider's.
	if enc.Encode(v) != nil || enc.Close() != nil {
		return "", true, kit.Problemf("spec cannot be rendered as YAML.")
	}

	return buf.String(), true, nil
}

// plain converts a Terraform value into maps, slices and scalars. Terraform
// gives a dynamic attribute every number as a NumberValue.
func plain(v attr.Value) (any, bool, error) {
	if v == nil || v.IsNull() {
		return nil, true, nil
	}

	if v.IsUnknown() {
		return nil, false, nil
	}

	list := func(elements []attr.Value) (any, bool, error) {
		out := make([]any, 0, len(elements))

		for _, e := range elements {
			x, known, err := plain(e)
			if err != nil || !known {
				return nil, known, err
			}

			out = append(out, x)
		}

		return out, true, nil
	}

	object := func(elements map[string]attr.Value) (any, bool, error) {
		out := make(map[string]any, len(elements))

		for k, e := range elements {
			x, known, err := plain(e)
			if err != nil || !known {
				return nil, known, err
			}

			out[k] = x
		}

		return out, true, nil
	}

	switch x := v.(type) {
	case basetypes.DynamicValue:
		if x.IsUnderlyingValueUnknown() {
			return nil, false, nil
		}

		return plain(x.UnderlyingValue())
	case basetypes.ObjectValue:
		return object(x.Attributes())
	case basetypes.MapValue:
		return object(x.Elements())
	case basetypes.ListValue:
		return list(x.Elements())
	case basetypes.TupleValue:
		return list(x.Elements())
	case basetypes.SetValue:
		return list(x.Elements())
	case basetypes.StringValue:
		return x.ValueString(), true, nil
	case basetypes.BoolValue:
		return x.ValueBool(), true, nil
	case basetypes.NumberValue:
		return number(x.ValueBigFloat()), true, nil
	default:
		return nil, true, kit.Problemf("spec holds a value of type %s, which compose has no form for.", v.Type(context.Background()))
	}
}

// number is an integer when f has no fraction, so 8080 renders as 8080 and
// not 8080.0.
func number(f *big.Float) any {
	if f.IsInt() {
		if i, acc := f.Int64(); acc == big.Exact {
			return i
		}

		i, _ := f.Int(nil)

		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: i.String()}
	}

	v, _ := f.Float64()

	return v
}

// composeName reports whether name is a compose file name DSM recognises.
func composeName(name string) bool {
	return slices.Contains(dsmcontainer.ComposeFileNames, name)
}

// waitIdle waits while DSM builds the project, which refuses every write
// with CodeBusy, and returns the project once it is not building. It returns
// found=false when DSM no longer lists the project, and an error when another
// project has its name by then.
func waitIdle(ctx context.Context, c *client.Client, budget time.Duration, p dsmcontainer.Project) (dsmcontainer.Project, bool, error) {
	if !p.StatusIs(dsmcontainer.StatusBuilding) {
		return p, true, nil
	}

	var (
		last  dsmcontainer.Project
		found bool
	)

	done, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		q, listed, err := dsmcontainer.Find(ctx, c, p.Name)
		if err != nil {
			return false, err
		}

		if listed && q.ID != p.ID {
			return false, kit.Problemf("%s", kit.ReplacedDetail(kind, p.Name, "id", q.ID, p.ID))
		}

		last, found = q, listed

		return !listed || !q.StatusIs(dsmcontainer.StatusBuilding), nil
	})
	if err == nil && !done {
		err = kit.Problemf("DSM is still building %s %q; retry once the build in Container Manager has finished", kind, p.Name)
	}

	return last, found, err
}

// projectOp is a build, start or stop of a project.
type projectOp struct {
	// name is what the operation is called in a diagnostic, such as Build,
	// and doing heads the error when it failed, such as Building.
	name, doing string
	send        func(context.Context, *client.Client, string) (string, error)
	// done reports a project that shows the operation's effect.
	done func(dsmcontainer.Project) bool
	// isBuild marks the build: the only operation that writes log, and whose
	// outcome updated_at and BUILD_FAILED tell when its reply was lost.
	isBuild bool
	// mustShow makes an operation DSM answered, but does not show, an error.
	// A build or start is not: a container may exit by itself.
	mustShow bool
}

var (
	buildOp = &projectOp{name: "Build", doing: "Building", send: dsmcontainer.Build, done: up, isBuild: true}
	startOp = &projectOp{name: "Start", doing: "Starting", send: dsmcontainer.Start, done: up}
	stopOp  = &projectOp{name: "Stop", doing: "Stopping", send: dsmcontainer.Stop, done: func(p dsmcontainer.Project) bool { return !live(p) }, mustShow: true}
)

// opOptions are how a project operation is run.
type opOptions struct {
	// lostReply bounds the wait for the outcome of an operation whose reply
	// was lost, and shown the wait for the status after one DSM answered.
	lostReply, shown time.Duration
	// withholdOutput keeps compose's output out of diagnostics, and unread.
	withholdOutput bool
}

// opResult is how a project operation ended, read from DSM when its reply was
// lost.
type opResult struct {
	// Err is the operation's error, nil when it worked.
	Err error
	// Warning is set when DSM reported an error but the operation took
	// effect.
	Warning error
	// Unshown is the status DSM still reports when a build or start worked
	// but the project does not show as running, such as when a container
	// exits right away.
	Unshown string
	// Last is the project as DSM showed it last when the operation worked;
	// its ID is empty when it was not read.
	Last dsmcontainer.Project
}

// live reports a project with containers running, whatever its status: one
// whose build failed keeps BUILD_FAILED through a stop, so its containers say.
func live(p dsmcontainer.Project) bool {
	return up(p) || running(p) > 0
}

// runProjectOp runs op on p, read with get just before, and decides its
// outcome. A build DSM refused is reported with the end of its log, unless
// opts withholds it. An operation whose reply was lost is decided by reading
// the project until DSM leaves BUILDING; it is never sent again. A build
// counts only when updated_at moved since p was read, which DSM does when a
// build starts, also one that changes nothing: a running project reads as
// running whether or not the build ran.
func runProjectOp(ctx context.Context, c *client.Client, opts opOptions, p dsmcontainer.Project, op *projectOp) opResult {
	opErr := func(err error, log string) opResult {
		e := &dsmcontainer.ActionError{Project: p.Name, Action: op.name, Err: err, Withheld: opts.withholdOutput}
		if !opts.withholdOutput {
			e.Tail = dsmcontainer.Tail(log, tailLines, tailWidth)
		}

		return opResult{Err: e}
	}

	out, err := op.send(ctx, c, p.ID)
	if err == nil {
		if code, ok := dsmcontainer.ExitCode(out); ok && code != 0 {
			return opErr(nil, out)
		}

		return confirmOp(ctx, c, opts.shown, p, op)
	}

	// Only a build writes log, so only a failed build's log is its own.
	failedBuild := func(err error) opResult {
		if opts.withholdOutput {
			return opErr(err, "")
		}

		log, logErr := dsmcontainer.Log(ctx, c, p.ID)
		if logErr != nil {
			log = ""
		}

		return opErr(err, log)
	}

	if !client.OutcomeUnknown(err) {
		if client.ErrorCode(err) == dsmcontainer.CodeBuildFailed {
			return failedBuild(err)
		}

		return opResult{Err: err}
	}

	var last dsmcontainer.Project

	settled, readErr := kit.Converge(ctx, opts.lostReply, func(ctx context.Context) (bool, error) {
		q, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return false, err
		}

		last = q

		return !q.StatusIs(dsmcontainer.StatusBuilding), nil
	})

	ran := !op.isBuild || (p.UpdatedAt != nil && last.UpdatedAt != nil && *p.UpdatedAt != *last.UpdatedAt)

	switch {
	case readErr != nil || !settled || !ran:
		return opResult{Err: err}
	case op.done(last):
		return opResult{Warning: err, Last: last}
	case op.isBuild && last.StatusIs(dsmcontainer.StatusBuildFailed):
		return failedBuild(err)
	default:
		return opResult{Err: err}
	}
}

// confirmOp reads the project after an operation DSM answered until it shows
// the operation.
func confirmOp(ctx context.Context, c *client.Client, budget time.Duration, p dsmcontainer.Project, op *projectOp) opResult {
	var last dsmcontainer.Project

	shown, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		q, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return false, err
		}

		last = q

		return op.done(q), nil
	})

	switch {
	case err != nil:
		return opResult{Err: err}
	case shown:
		return opResult{Last: last}
	case op.mustShow:
		return opResult{Err: kit.Problemf("DSM answered the %s of %s %q, but still reports it %s, with %d containers running",
			strings.ToLower(op.name), kind, p.Name, last.StatusName(), running(last))}
	default:
		return opResult{Unshown: last.StatusName(), Last: last}
	}
}

// running is how many of the project's containers get shows running.
func running(p dsmcontainer.Project) int {
	if p.Running == nil {
		return 0
	}

	return *p.Running
}

// folderOf returns the project folder a compose file lies in.
func folderOf(composeFile string) string {
	return path.Dir(composeFile)
}

// stringList is a list of strings as Terraform holds it.
func stringList(values []string) types.List {
	elements := make([]attr.Value, 0, len(values))
	for _, v := range values {
		elements = append(elements, types.StringValue(v))
	}

	return types.ListValueMust(types.StringType, elements)
}

// orNull is v, or null when v is empty: DSM reports an unset value as "".
func orNull(v string) types.String {
	if v == "" {
		return types.StringNull()
	}

	return types.StringValue(v)
}

// union returns the strings in a or b, sorted, each once.
func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)

	return slices.Compact(out)
}

// without returns the strings of a that b lacks.
func without(a, b []string) []string {
	var out []string

	for _, v := range a {
		if !slices.Contains(b, v) {
			out = append(out, v)
		}
	}

	return out
}

// timeLeft is how long ctx, which has a deadline, still has.
func timeLeft(ctx context.Context) time.Duration {
	deadline, _ := ctx.Deadline()

	return time.Until(deadline)
}
