package task_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/task"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// failures collects what the fake reports instead of failing the test. The
// fake reports from its server's goroutines.
type failures struct {
	testing.TB
	mu  sync.Mutex
	got []string
}

func (f *failures) Helper() {}

func (f *failures) Errorf(format string, args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.got = append(f.got, fmt.Sprintf(format, args...))
}

// take returns what was reported since the last take, one report per line.
func (f *failures) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	got := strings.Join(f.got, "\n")
	f.got = nil

	return got
}

// The fake answers a monthly schedule without a week as DSM was recorded doing,
// in a plain set, and fails the test on the other writes.
func TestFakeMonthlyWithoutWeek(t *testing.T) {
	t.Parallel()

	reported := &failures{TB: t}
	f := dsmfake.New(reported)
	id := f.AddScheduledTask("tfacc-week", f.Username, "true")

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	// The write guard lets a write name only an id a read has shown.
	if _, found, err := task.FindScheduled(ctx, c, id); err != nil || !found {
		t.Fatalf("find the task: %v, %v", found, err)
	}

	monthly := task.Schedule{Frequency: task.FrequencyMonthly, DaysOfWeek: []string{"sunday"}, WeeksOfMonth: []string{"first"}, DateRepeat: "none", Hour: 2}

	for _, tc := range []struct {
		m    client.Method
		want string
	}{
		{m: task.MethodScheduledSet},
		{m: task.MethodScheduledCreate, want: "SYNO.Core.TaskScheduler.create of a monthly schedule without a week"},
		{m: task.MethodScheduledRootCreate, want: "SYNO.Core.TaskScheduler.Root.create of a monthly schedule without a week"},
		{m: task.MethodScheduledRootSet, want: "SYNO.Core.TaskScheduler.Root.set of a monthly schedule without a week"},
	} {
		p := scheduledParams(t, task.ScheduledSpec{Name: "tfacc-week", Owner: f.Username, Schedule: monthly}, f.Username)

		schedule, ok := p["schedule"].(map[string]any)
		if !ok {
			t.Fatalf("the schedule sent is %T", p["schedule"])
		}

		schedule["monthly_week"] = []string{}

		if tc.m.Name == "set" {
			p["id"] = id
			delete(p, "type")
		}

		err := c.Call(ctx, tc.m, p, nil)
		if err == nil {
			t.Errorf("%s.%s was answered with success", tc.m.API, tc.m.Name)
		}

		got := reported.take()

		if tc.want != "" {
			if !strings.Contains(got, tc.want) {
				t.Errorf("%s.%s: the fake reported %q, want it to say %q", tc.m.API, tc.m.Name, got, tc.want)
			}

			continue
		}

		if got != "" || client.ErrorCode(err) != task.CodeEventFailed {
			t.Errorf("%s.%s answered %v and the fake reported %q, want code %d and no report", tc.m.API, tc.m.Name, err, got, task.CodeEventFailed)
		}
	}
}
