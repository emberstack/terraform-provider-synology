package container

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	sleeper = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
	broken  = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
)

// budgets for the tests: one read for an answered action, a short wait for
// a lost one.
var testBudgets = [2]time.Duration{time.Second, 0}

// actionFake is a fake with one project, tfacc-p, in status, and a client
// that has read it.
func actionFake(t *testing.T, content, status string) (*dsmfake.Fake, *client.Client, dsmcontainer.Project) {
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

func TestRunActionLostBuild(t *testing.T) {
	t.Parallel()

	t.Run("not run", func(t *testing.T) {
		t.Parallel()

		// A running project reads as running whether or not the build ran;
		// updated_at tells.
		f, c, p := actionFake(t, sleeper, dsmcontainer.StatusRunning)
		f.FailOnce("SYNO.Docker.Project.build", 119)

		got := runAction(context.Background(), c, testBudgets, p, buildAction, true)
		if got.Err == nil || got.Warning != nil || client.ErrorCode(got.Err) != 119 {
			t.Fatalf("runAction = %+v, want the lost reply as the error", got)
		}
	})

	t.Run("run", func(t *testing.T) {
		t.Parallel()

		f, c, p := actionFake(t, sleeper, dsmcontainer.StatusRunning)
		f.FailAfterOnce("SYNO.Docker.Project.build", 100)

		if got := runAction(context.Background(), c, testBudgets, p, buildAction, true); got.Err != nil || got.Warning == nil {
			t.Fatalf("runAction = %+v, want a warning", got)
		}
	})

	t.Run("run and failed", func(t *testing.T) {
		t.Parallel()

		f, c, p := actionFake(t, broken, dsmcontainer.StatusStopped)
		f.FailAfterOnce("SYNO.Docker.Project.build", 100)

		got := runAction(context.Background(), c, testBudgets, p, buildAction, true)

		var actionErr *dsmcontainer.ActionError
		if !errors.As(got.Err, &actionErr) || !strings.Contains(strings.Join(actionErr.Tail, "\n"), "pull access denied") {
			t.Fatalf("runAction = %+v, want the failed build with its log", got)
		}
	})

	t.Run("failed before", func(t *testing.T) {
		t.Parallel()

		// BUILD_FAILED from an earlier build, and this one never ran: the
		// log is not this build's.
		f, c, p := actionFake(t, broken, dsmcontainer.StatusBuildFailed)
		f.FailOnce("SYNO.Docker.Project.build", 119)

		got := runAction(context.Background(), c, testBudgets, p, buildAction, true)

		var actionErr *dsmcontainer.ActionError
		if got.Err == nil || errors.As(got.Err, &actionErr) {
			t.Fatalf("runAction = %+v, want the lost reply without a log", got)
		}
	})
}

func TestRunActionStartWithoutContainers(t *testing.T) {
	t.Parallel()

	f, c, p := actionFake(t, sleeper, dsmcontainer.StatusCreated)

	got := runAction(context.Background(), c, testBudgets, p, startAction, true)
	if client.ErrorCode(got.Err) != dsmcontainer.CodeStartFailed {
		t.Fatalf("runAction = %+v, want code %d", got, dsmcontainer.CodeStartFailed)
	}

	if n := f.Calls("SYNO.Docker.Project.log"); n != 0 {
		t.Fatalf("log read %d times; DSM writes none for this start", n)
	}
}

func TestRunActionStopFailedBuild(t *testing.T) {
	t.Parallel()

	// A failed rebuild keeps the old containers running under BUILD_FAILED.
	f, c, _ := actionFake(t, sleeper, dsmcontainer.StatusRunning)
	f.SetContainerStatus("tfacc-p", dsmcontainer.StatusBuildFailed)

	p := read(t, c)
	if !live(p) || up(p) {
		t.Fatalf("project %s with %d running reads live %v, up %v", p.StatusName(), running(p), live(p), up(p))
	}

	if got := runAction(context.Background(), c, testBudgets, p, stopAction, true); got.Err != nil {
		t.Fatalf("stop = %+v", got)
	}

	if q, _ := f.FindContainerProject("tfacc-p"); q.Running || q.Status != dsmcontainer.StatusBuildFailed {
		t.Fatalf("after the stop, the project is %s with containers running %v", q.Status, q.Running)
	}
}

func TestConfirm(t *testing.T) {
	t.Parallel()

	t.Run("stop not shown", func(t *testing.T) {
		t.Parallel()

		f, c, p := actionFake(t, sleeper, dsmcontainer.StatusRunning)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusRunning) })

		got := runAction(context.Background(), c, [2]time.Duration{0, 0}, p, stopAction, true)
		if got.Err == nil || !strings.Contains(got.Err.Error(), "still reports it RUNNING, with 1 containers running") {
			t.Fatalf("runAction = %+v", got)
		}
	})

	t.Run("build not shown", func(t *testing.T) {
		t.Parallel()

		f, c, p := actionFake(t, sleeper, dsmcontainer.StatusStopped)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", "EXITED_SOMEHOW") })

		got := runAction(context.Background(), c, [2]time.Duration{0, 0}, p, buildAction, true)
		if got.Err != nil || got.Unshown != "an unknown status" {
			t.Fatalf("runAction = %+v, want the unknown status unnamed", got)
		}

		p = read(t, c)
		f.BeforeContainerCall("get", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusError) })

		if got := runAction(context.Background(), c, [2]time.Duration{0, 0}, p, startAction, true); got.Err != nil || got.Unshown != dsmcontainer.StatusError {
			t.Fatalf("runAction = %+v, want ERROR", got)
		}
	})
}

func TestWaitIdle(t *testing.T) {
	t.Parallel()

	f, c, p := actionFake(t, sleeper, dsmcontainer.StatusBuilding)
	f.BeforeContainerCall("list", func() { f.SetContainerStatus("tfacc-p", dsmcontainer.StatusRunning) })

	q, err := waitIdle(context.Background(), c, time.Second, p)
	if err != nil || q.StatusName() != dsmcontainer.StatusRunning {
		t.Fatalf("waitIdle = %s, %v", q.StatusName(), err)
	}

	f.SetContainerStatus("tfacc-p", dsmcontainer.StatusBuilding)

	if _, err := waitIdle(context.Background(), c, 0, p); err == nil || !strings.Contains(err.Error(), "still building") {
		t.Fatalf("waitIdle = %v, want still building", err)
	}
}

// The write guard admits a project only when its shared folder, too, has the
// test prefix.
func TestGuardNeedsPrefixedShare(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "docker", "vol_path": "/volume1", "desc": "", "uuid": "uuid-d",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}
	f.AddContainerProject("tfacc-p", "/docker/app", sleeper, dsmcontainer.StatusRunning, false)

	c, _ := dsmtest.FakeClient(t, f)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	p := read(t, c)

	if _, err := dsmcontainer.Stop(context.Background(), c, p.ID); err == nil || client.OutcomeUnknown(err) {
		t.Fatalf("stop of a project outside a prefixed shared folder = %v, want a refusal", err)
	}

	if n := f.Calls("SYNO.Docker.Project.stop"); n != 0 {
		t.Fatalf("stop reached DSM %d times", n)
	}
}

// With a compose file the provider never writes, a failed build's output is
// never read or shown: compose quotes the file in its errors, and the file
// may hold secrets. The error points to Container Manager's action log.
func TestRunActionWithholdsOutput(t *testing.T) {
	t.Parallel()

	for name, lose := range map[string]bool{"answered": false, "reply lost": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, c, p := actionFake(t, broken, dsmcontainer.StatusStopped)
			if lose {
				f.FailAfterOnce("SYNO.Docker.Project.build", 100)
			}

			got := runAction(context.Background(), c, testBudgets, p, buildAction, false)

			var actionErr *dsmcontainer.ActionError
			if !errors.As(got.Err, &actionErr) || !actionErr.Withheld || len(actionErr.Tail) > 0 {
				t.Fatalf("runAction = %+v, want the failed build without its output", got)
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
