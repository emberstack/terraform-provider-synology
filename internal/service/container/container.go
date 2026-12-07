// Package container holds synology_container_project and
// synology_container_projects: Container Manager projects.
package container

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"path"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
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

// sum is the hex SHA-256 of content.
func sum(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// up reports a status in which the project's containers are, or are being,
// started: the ones running = false stops.
func up(p dsmcontainer.Project) bool {
	return p.StatusIs(dsmcontainer.StatusRunning, dsmcontainer.StatusWarning, dsmcontainer.StatusBuilding)
}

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
		return "", true, fmt.Errorf("spec must be an object, such as { services = { ... } }")
	}

	var buf bytes.Buffer

	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)

	if err := enc.Encode(v); err != nil {
		return "", true, fmt.Errorf("spec cannot be rendered as YAML: %w", err)
	}

	if err := enc.Close(); err != nil {
		return "", true, fmt.Errorf("spec cannot be rendered as YAML: %w", err)
	}

	return buf.String(), true, nil
}

// plain converts a Terraform value into maps, slices and scalars.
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
	case basetypes.Int64Value:
		return x.ValueInt64(), true, nil
	case basetypes.Int32Value:
		return x.ValueInt32(), true, nil
	case basetypes.Float64Value:
		return x.ValueFloat64(), true, nil
	case basetypes.Float32Value:
		return x.ValueFloat32(), true, nil
	case basetypes.NumberValue:
		return number(x.ValueBigFloat()), true, nil
	default:
		return nil, true, fmt.Errorf("spec holds a value of type %s, which compose has no form for", v.Type(context.Background()))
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
// with CodeBusy, and returns the project once it is not building.
func waitIdle(ctx context.Context, c *client.Client, budget time.Duration, p dsmcontainer.Project) (dsmcontainer.Project, error) {
	if !p.StatusIs(dsmcontainer.StatusBuilding) {
		return p, nil
	}

	current := p

	done, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		q, found, err := dsmcontainer.Find(ctx, c, p.Name)
		if err != nil || !found {
			return !found && err == nil, err
		}

		current = q

		return !q.StatusIs(dsmcontainer.StatusBuilding), nil
	})

	switch {
	case err != nil:
		return current, err
	case !done:
		return current, kit.Problemf("DSM is still building %s %q; retry once the build in Container Manager has finished", kind, p.Name)
	}

	return current, nil
}

// actionResult is how a build, start or stop ended, read from DSM when its
// reply was lost.
type actionResult struct {
	// Err is the action's error, nil when it worked.
	Err error
	// Warning is set when DSM reported an error but the action took effect.
	Warning error
	// Unshown is the status DSM still reports when a build or start worked
	// but the project does not show as running, such as when a container
	// exits right away.
	Unshown string
	// Last is the project as DSM showed it last when the action worked; its
	// ID is empty when it was not read.
	Last dsmcontainer.Project
}

// action is a build, start or stop.
type projectOp struct {
	name string
	send func(context.Context, *client.Client, string) (string, error)
	// done reports a project that shows the action's effect.
	done func(dsmcontainer.Project) bool
}

var (
	buildAction = projectOp{name: "Build", send: dsmcontainer.Build, done: up}
	startAction = projectOp{name: "Start", send: dsmcontainer.Start, done: up}
	stopAction  = projectOp{name: "Stop", send: dsmcontainer.Stop, done: idle}
)

// idle reports a project whose containers are all stopped. A project whose
// build failed keeps BUILD_FAILED through a stop, so its containers say.
func idle(p dsmcontainer.Project) bool {
	return !up(p) && (p.Running == nil || *p.Running == 0)
}

// live reports a project with containers running, whatever its status.
func live(p dsmcontainer.Project) bool {
	return up(p) || (p.Running != nil && *p.Running > 0)
}

// runAction runs a build, start or stop of p, read with get just before, and
// decides its outcome. A build DSM refused is reported with the end of its
// log when showLog is set, and without any of it otherwise. An action whose
// reply was lost is decided by reading the project until DSM leaves BUILDING;
// it is never sent again. A build counts only when updated_at moved since p
// was read, which DSM does when a build starts, also one that changes
// nothing: a running project reads as running whether or not the build ran.
func runAction(ctx context.Context, c *client.Client, budgets [2]time.Duration, p dsmcontainer.Project, a projectOp, showLog bool) actionResult {
	budget, show := budgets[0], budgets[1]

	actionErr := func(err error, log string) actionResult {
		e := &dsmcontainer.ActionError{Project: p.Name, Action: a.name, Err: err, Withheld: !showLog}
		if showLog {
			e.Tail = dsmcontainer.Tail(log, tailLines, tailWidth)
		}

		return actionResult{Err: e}
	}

	out, err := a.send(ctx, c, p.ID)
	if err == nil {
		if code, ok := dsmcontainer.ExitCode(out); ok && code != 0 {
			return actionErr(nil, out)
		}

		return confirm(ctx, c, show, p, a)
	}

	// Only a build writes log, so only a failed build's log is its own.
	failed := func(err error) actionResult {
		if !showLog {
			return actionErr(err, "")
		}

		log, logErr := dsmcontainer.Log(ctx, c, p.ID)
		if logErr != nil {
			log = ""
		}

		return actionErr(err, log)
	}

	if !client.OutcomeUnknown(err) {
		if client.ErrorCode(err) == dsmcontainer.CodeBuildFailed {
			return failed(err)
		}

		return actionResult{Err: err}
	}

	var last dsmcontainer.Project

	settled, readErr := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		q, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return false, err
		}

		last = q

		return !q.StatusIs(dsmcontainer.StatusBuilding), nil
	})

	built := a.name != buildAction.name || (p.UpdatedAt != nil && last.UpdatedAt != nil && *p.UpdatedAt != *last.UpdatedAt)

	switch {
	case readErr != nil || !settled || !built:
		return actionResult{Err: err}
	case a.done(last):
		return actionResult{Warning: err, Last: last}
	case a.name == buildAction.name && last.StatusIs(dsmcontainer.StatusBuildFailed):
		return failed(err)
	default:
		return actionResult{Err: err}
	}
}

// confirm reads the project after an action DSM answered until it shows the
// action. A stop that does not show is an error; a build or start is not,
// because a container may exit by itself.
func confirm(ctx context.Context, c *client.Client, budget time.Duration, p dsmcontainer.Project, a projectOp) actionResult {
	var last dsmcontainer.Project

	shown, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		q, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return false, err
		}

		last = q

		return a.done(q), nil
	})

	switch {
	case err != nil:
		return actionResult{Err: err}
	case shown:
		return actionResult{Last: last}
	case a.name == stopAction.name:
		return actionResult{Err: kit.Problemf("DSM answered the stop of %s %q, but still reports it %s, with %d containers running",
			kind, p.Name, last.StatusName(), running(last))}
	default:
		return actionResult{Unshown: last.StatusName(), Last: last}
	}
}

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
