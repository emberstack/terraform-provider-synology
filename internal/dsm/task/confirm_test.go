package task_test

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Root writes in parallel never confirm the password in between another
// write's confirmation and that write: each pair holds one lock, so a DSM
// that keeps only its latest confirmation would refuse none of them.
func TestRootWritesHoldTheirConfirmation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	var (
		mu    sync.Mutex
		calls []string
	)

	// The order of the calls the fake receives. A root write takes a while
	// to arrive, so that without the lock another write's confirmation
	// arrives first.
	serve := f.Server.Config.Handler
	f.Server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		r.Body = io.NopCloser(strings.NewReader(string(raw)))

		key := form.Get("api") + "." + form.Get("method")
		if strings.Contains(key, ".Root.") {
			time.Sleep(10 * time.Millisecond)
		}

		mu.Lock()
		calls = append(calls, key)
		mu.Unlock()

		serve.ServeHTTP(w, r)
	})

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	scheduled := task.ScheduledSpec{Name: "tfacc-root", Owner: task.RootOwner, Enabled: false, Script: "true",
		Schedule: task.Schedule{Frequency: task.FrequencyDaily, DateRepeat: "none", Hour: 3}}

	id, err := task.CreateScheduled(ctx, c, scheduled)
	if err != nil {
		t.Fatal(err)
	}

	// The write guard lets a write name only an id a read has shown.
	if _, found, err := task.FindScheduled(ctx, c, id); err != nil || !found {
		t.Fatalf("find the task: %v, %v", found, err)
	}

	triggered := task.TriggeredSpec{Name: "tfacc-boot", Owner: task.RootOwner, Event: "bootup", Script: "true"}
	if err := task.CreateTriggered(ctx, c, triggered); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	errs := make(chan error, 8)

	for i := range 8 {
		wg.Add(1)

		go func() {
			defer wg.Done()

			if i%2 == 0 {
				errs <- task.SetScheduled(ctx, c, id, "", scheduled)
			} else {
				errs <- task.SetTriggered(ctx, c, triggered)
			}
		}()
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		if err != nil {
			t.Errorf("a root write failed: %v", err)
		}
	}

	mu.Lock()
	defer mu.Unlock()

	pending := false

	for _, key := range calls {
		switch key {
		case "SYNO.Core.User.PasswordConfirm.auth":
			if pending {
				t.Fatalf("a confirmation came between another one and its write: %v", calls)
			}

			pending = true
		case "SYNO.Core.TaskScheduler.Root.create", "SYNO.Core.TaskScheduler.Root.set",
			"SYNO.Core.EventScheduler.Root.create", "SYNO.Core.EventScheduler.Root.set":
			pending = false
		}
	}
}

// A confirmation needs the password the fake's user table holds for the
// account, as a sign-in does: after someone changes it in DSM, a root write is
// not sent until the client has the new one.
func TestRootWriteConfirmsWithTheUserTable(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	// Signs in: the session outlives the password change.
	if _, err := task.List(ctx, c); err != nil {
		t.Fatal(err)
	}

	f.SetUserPassword(f.Username, "changed")

	spec := task.ScheduledSpec{Name: "tfacc-root", Owner: task.RootOwner, Script: "true", Schedule: weekly}

	if _, err := task.CreateScheduled(ctx, c, spec); client.ErrorCode(err) != 3121 {
		t.Fatalf("a root create confirmed with the old password answered %v, want code 3121", err)
	}

	if n := f.Calls("SYNO.Core.TaskScheduler.Root.create"); n != 0 {
		t.Errorf("the create was sent %d times without a confirmation", n)
	}

	c.AdoptPassword(client.NewSecret("changed"))

	if _, err := task.CreateScheduled(ctx, c, spec); err != nil {
		t.Errorf("a root create confirmed with the changed password: %v", err)
	}
}
