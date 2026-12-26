package container

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	sleeper = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
	broken  = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
)

// testOptions wait shortly for a lost reply, and read once after an answer.
var testOptions = opOptions{lostReply: time.Second}

// projectFake is a fake with one project, tfacc-p, in status, and a client
// that has read it.
func projectFake(t *testing.T, content, status string) (*dsmfake.Fake, *client.Client, dsmcontainer.Project) {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}
	f.AddContainerProject("tfacc-p", "/tfacc-s/app", content, status, false)

	c, _ := dsmtest.FakeClient(t, f)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	return f, c, read(t, c)
}

func read(t *testing.T, c *client.Client) dsmcontainer.Project {
	t.Helper()

	p, found, err := dsmcontainer.Find(context.Background(), c, "tfacc-p")
	if err != nil || !found {
		t.Fatalf("find: %v, %v", found, err)
	}

	full, err := dsmcontainer.Get(context.Background(), c, p.ID)
	if err != nil {
		t.Fatal(err)
	}

	return full
}

func TestContainerProjectOpLostBuild(t *testing.T) {
	t.Parallel()

	t.Run("not run", func(t *testing.T) {
		t.Parallel()

		// A running project reads as running whether or not the build ran;
		// updated_at tells.
		f, c, p := projectFake(t, sleeper, dsmcontainer.StatusRunning)
		f.FailOnce("SYNO.Docker.Project.build", 119)

		got := runProjectOp(context.Background(), c, testOptions, p, buildOp)
		if got.Err == nil || got.Warning != nil || client.ErrorCode(got.Err) != 119 {
			t.Fatalf("runProjectOp = %+v, want the lost reply as the error", got)
		}
	})

	t.Run("run", func(t *testing.T) {
		t.Parallel()

		f, c, p := projectFake(t, sleeper, dsmcontainer.StatusRunning)
		f.FailAfterOnce("SYNO.Docker.Project.build", 100)

		if got := runProjectOp(context.Background(), c, testOptions, p, buildOp); got.Err != nil || got.Warning == nil {
			t.Fatalf("runProjectOp = %+v, want a warning", got)
		}
	})

	t.Run("run and failed", func(t *testing.T) {
		t.Parallel()

		f, c, p := projectFake(t, broken, dsmcontainer.StatusStopped)
		f.FailAfterOnce("SYNO.Docker.Project.build", 100)

		got := runProjectOp(context.Background(), c, testOptions, p, buildOp)

		var opErr *dsmcontainer.ActionError
		if !errors.As(got.Err, &opErr) || !strings.Contains(strings.Join(opErr.Tail, "\n"), "pull access denied") {
			t.Fatalf("runProjectOp = %+v, want the failed build with its log", got)
		}
	})

	t.Run("failed before", func(t *testing.T) {
		t.Parallel()

		// BUILD_FAILED from an earlier build, and this one never ran: the
		// log is not this build's.
		f, c, p := projectFake(t, broken, dsmcontainer.StatusBuildFailed)
		f.FailOnce("SYNO.Docker.Project.build", 119)

		got := runProjectOp(context.Background(), c, testOptions, p, buildOp)

		var opErr *dsmcontainer.ActionError
		if got.Err == nil || errors.As(got.Err, &opErr) {
			t.Fatalf("runProjectOp = %+v, want the lost reply without a log", got)
		}
	})
}

func TestContainerProjectOpStartWithoutContainers(t *testing.T) {
	t.Parallel()

	f, c, p := projectFake(t, sleeper, dsmcontainer.StatusCreated)

	got := runProjectOp(context.Background(), c, testOptions, p, startOp)
	if client.ErrorCode(got.Err) != dsmcontainer.CodeStartFailed {
		t.Fatalf("runProjectOp = %+v, want code %d", got, dsmcontainer.CodeStartFailed)
	}

	if n := f.Calls("SYNO.Docker.Project.log"); n != 0 {
		t.Fatalf("log read %d times; DSM writes none for this start", n)
	}
}

func TestContainerProjectOpStopFailedBuild(t *testing.T) {
	t.Parallel()

	// A failed rebuild keeps the old containers running under BUILD_FAILED.
	f, c, _ := projectFake(t, sleeper, dsmcontainer.StatusRunning)
	f.SetContainerStatus("tfacc-p", dsmcontainer.StatusBuildFailed)

	p := read(t, c)
	if !live(p) || up(p) {
		t.Fatalf("project %s with %d running reads live %v, up %v", p.StatusName(), running(p), live(p), up(p))
	}

	if got := runProjectOp(context.Background(), c, testOptions, p, stopOp); got.Err != nil {
		t.Fatalf("stop = %+v", got)
	}

	if q, _ := f.FindContainerProject("tfacc-p"); q.Running || q.Status != dsmcontainer.StatusBuildFailed {
		t.Fatalf("after the stop, the project is %s with containers running %v", q.Status, q.Running)
	}
}

func TestContainerProjectOpUnconfirmed(t *testing.T) {
	t.Parallel()

	t.Run("stop not shown", func(t *testing.T) {
		t.Parallel()

		f, c, p := projectFake(t, sleeper, dsmcontainer.StatusRunning)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusRunning) })

		got := runProjectOp(context.Background(), c, opOptions{}, p, stopOp)
		if got.Err == nil || !strings.Contains(got.Err.Error(), "still reports it RUNNING, with 1 containers running") {
			t.Fatalf("runProjectOp = %+v", got)
		}
	})

	t.Run("build not shown", func(t *testing.T) {
		t.Parallel()

		f, c, p := projectFake(t, sleeper, dsmcontainer.StatusStopped)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", "EXITED_SOMEHOW") })

		got := runProjectOp(context.Background(), c, opOptions{}, p, buildOp)
		if got.Err != nil || got.Unshown != "an unknown status" {
			t.Fatalf("runProjectOp = %+v, want the unknown status unnamed", got)
		}

		p = read(t, c)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusError) })

		if got := runProjectOp(context.Background(), c, opOptions{}, p, startOp); got.Err != nil || got.Unshown != dsmcontainer.StatusError {
			t.Fatalf("runProjectOp = %+v, want ERROR", got)
		}
	})
}

func TestContainerProjectWaitIdle(t *testing.T) {
	t.Parallel()

	f, c, p := projectFake(t, sleeper, dsmcontainer.StatusBuilding)

	if _, _, err := waitIdle(context.Background(), c, 0, p); err == nil || !strings.Contains(err.Error(), "still building") {
		t.Fatalf("waitIdle = %v, want still building", err)
	}

	f.BeforeContainerCall("list", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusRunning) })

	q, found, err := waitIdle(context.Background(), c, time.Second, p)
	if err != nil || !found || q.StatusName() != dsmcontainer.StatusRunning {
		t.Fatalf("waitIdle = %s, %v, %v", q.StatusName(), found, err)
	}

	// Another project under the name is not the one waited for.
	f.ReplaceContainerProject("tfacc-p")

	other, _ := f.FindContainerProject("tfacc-p")
	if _, _, err := waitIdle(context.Background(), c, time.Second, p); err == nil || !strings.Contains(err.Error(), other.ID) {
		t.Fatalf("waitIdle = %v, want the replacement's id %s in the error", err, other.ID)
	}

	f.RemoveContainerProject("tfacc-p")

	if _, found, err := waitIdle(context.Background(), c, time.Second, p); err != nil || found {
		t.Fatalf("waitIdle = %v, %v, want the project gone", found, err)
	}
}

func TestContainerProjectDecideOp(t *testing.T) {
	t.Parallel()

	running := projectView{built: true, up: true, live: true, hasContainers: true}
	stopped := projectView{built: true, hasContainers: true}

	for name, tc := range map[string]struct {
		running bool
		view    projectView
		ch      changes
		want    *projectOp
	}{
		"runs as configured":         {true, running, changes{}, nil},
		"stopped":                    {true, stopped, changes{}, startOp},
		"content not built":          {true, projectView{up: true, live: true, hasContainers: true}, changes{}, buildOp},
		"stopped without containers": {true, projectView{built: true}, changes{}, buildOp},
		"triggers changed":           {true, running, changes{triggers: true}, buildOp},
		"file written":               {true, running, changes{write: true}, buildOp},
		"last build failed":          {true, projectView{built: true, live: true, hasContainers: true}, changes{failed: true}, buildOp},
		"to stop":                    {false, running, changes{}, stopOp},
		"to stop, changed":           {false, running, changes{triggers: true, write: true}, stopOp},
		"to stop, build failed":      {false, projectView{live: true, hasContainers: true}, changes{failed: true}, stopOp},
		"stopped as configured":      {false, stopped, changes{}, nil},
		"changed while stopped":      {false, stopped, changes{triggers: true, write: true}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := decideOp(tc.running, tc.view, tc.ch); got != tc.want {
				t.Fatalf("decideOp = %s, want %s", opName(got), opName(tc.want))
			}
		})
	}
}

func opName(op *projectOp) string {
	if op == nil {
		return "nothing"
	}

	return op.name
}

// content_sha256 in users' state is the hash of the rendered spec: output
// that changes here rebuilds every project written as a spec.
func TestContainerProjectRenderSpec(t *testing.T) {
	t.Parallel()

	text := func(v string) attr.Value { return types.StringValue(v) }
	integer := func(v string) attr.Value {
		i, ok := new(big.Int).SetString(v, 10)
		if !ok {
			t.Fatalf("%s is not an integer", v)
		}

		return types.NumberValue(new(big.Float).SetInt(i))
	}
	object := func(attributes map[string]attr.Value) attr.Value {
		attributeTypes := make(map[string]attr.Type, len(attributes))
		for name, v := range attributes {
			attributeTypes[name] = v.Type(context.Background())
		}

		return types.ObjectValueMust(attributeTypes, attributes)
	}
	tuple := func(elements ...attr.Value) attr.Value {
		elementTypes := make([]attr.Type, 0, len(elements))
		for _, v := range elements {
			elementTypes = append(elementTypes, v.Type(context.Background()))
		}

		return types.TupleValueMust(elementTypes, elements)
	}

	for name, tc := range map[string]struct {
		value attr.Value
		want  string
	}{
		"plain string":         {text("alpine:3.20"), "x: alpine:3.20\n"},
		"duration":             {text("10s"), "x: 10s\n"},
		"port mapping":         {text("8080:80"), "x: 8080:80\n"},
		"variable":             {text("${VAR}"), "x: ${VAR}\n"},
		"yes":                  {text("yes"), "x: \"yes\"\n"},
		"on":                   {text("on"), "x: \"on\"\n"},
		"true as a string":     {text("true"), "x: \"true\"\n"},
		"null as a string":     {text("null"), "x: \"null\"\n"},
		"tilde":                {text("~"), "x: \"~\"\n"},
		"empty string":         {text(""), "x: \"\"\n"},
		"version":              {text("1.0"), "x: \"1.0\"\n"},
		"leading zero":         {text("08"), "x: \"08\"\n"},
		"sexagesimal":          {text("22:22"), "x: \"22:22\"\n"},
		"date":                 {text("2026-01-02"), "x: \"2026-01-02\"\n"},
		"comment sign":         {text("# c"), "x: '# c'\n"},
		"mapping sign":         {text("a: b"), "x: 'a: b'\n"},
		"leading space":        {text(" lead"), "x: ' lead'\n"},
		"alias sign":           {text("*"), "x: '*'\n"},
		"tab":                  {text("tab\there"), "x: \"tab\\there\"\n"},
		"lines":                {text("a\nb\n"), "x: |\n  a\n  b\n"},
		"lines, no final one":  {text("a\nb"), "x: |-\n  a\n  b\n"},
		"null":                 {types.DynamicNull(), "x: null\n"},
		"bool":                 {types.BoolValue(true), "x: true\n"},
		"integer":              {integer("8080"), "x: 8080\n"},
		"fraction":             {types.NumberValue(big.NewFloat(0.5)), "x: 0.5\n"},
		"past int64":           {integer("9223372036854775808"), "x: 9223372036854775808\n"},
		"past uint64":          {integer("18446744073709551616"), "x: !!int 18446744073709551616\n"},
		"empty object":         {object(nil), "x: {}\n"},
		"empty list":           {tuple(), "x: []\n"},
		"list of objects":      {tuple(object(map[string]attr.Value{"b": integer("2"), "a": integer("1")})), "x:\n  - a: 1\n    b: 2\n"},
		"nested list":          {tuple(tuple(integer("1"))), "x:\n  - - 1\n"},
		"keys in natural sort": {object(map[string]attr.Value{"a10": integer("1"), "a2": integer("1")}), "x:\n  a2: 1\n  a10: 1\n"},
		"key to quote":         {object(map[string]attr.Value{"on": integer("1")}), "x:\n  \"on\": 1\n"},
	} {
		got, known, err := renderSpec(types.DynamicValue(object(map[string]attr.Value{"x": tc.value})))
		if err != nil || !known || got != tc.want {
			t.Errorf("%s: renderSpec = %q, %v, %v, want %q", name, got, known, err, tc.want)
		}
	}

	if _, known, err := renderSpec(types.DynamicValue(object(map[string]attr.Value{"x": types.StringUnknown()}))); known || err != nil {
		t.Errorf("a spec with an unknown value reads known %v, %v", known, err)
	}

	if _, _, err := renderSpec(types.DynamicValue(text("x"))); err == nil || !strings.Contains(err.Error(), "spec must be an object") {
		t.Errorf("a string as the spec = %v, want a refusal", err)
	}
}

// With a compose file the provider never writes, a failed build's output is
// never read or shown: compose quotes the file in its errors, and the file
// may hold secrets. The error points to Container Manager's action log.
func TestContainerProjectOpWithholdsOutput(t *testing.T) {
	t.Parallel()

	for name, lose := range map[string]bool{"answered": false, "reply lost": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, c, p := projectFake(t, broken, dsmcontainer.StatusStopped)
			if lose {
				f.FailAfterOnce("SYNO.Docker.Project.build", 100)
			}

			got := runProjectOp(context.Background(), c, opOptions{lostReply: time.Second, withholdOutput: true}, p, buildOp)

			var opErr *dsmcontainer.ActionError
			if !errors.As(got.Err, &opErr) || !opErr.Withheld || len(opErr.Tail) > 0 {
				t.Fatalf("runProjectOp = %+v, want the failed build without its output", got)
			}

			if msg := got.Err.Error(); strings.Contains(msg, "registry.invalid") || !strings.Contains(msg, "Action log") {
				t.Fatalf("error %q shows compose's output or does not point to the action log", msg)
			}

			if n := f.Calls("SYNO.Docker.Project.log"); n != 0 {
				t.Fatalf("log read %d times; it is never read for a compose file the provider does not write", n)
			}
		})
	}
}
