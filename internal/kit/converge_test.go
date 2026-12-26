package kit_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	errBusy    = &client.APIError{Code: 117}
	errRefused = &client.APIError{Code: 3206}
)

// Converge reads at 0.5, 1.5, 3.5 and 7.5 s, then every 5 s, and once more
// when the budget ends.
func TestConvergeSchedule(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		budget time.Duration
		want   []time.Duration
	}{
		"no budget":     {0, []time.Duration{0}},
		"half a second": {500 * time.Millisecond, []time.Duration{0, 500 * time.Millisecond}},
		"20 seconds": {20 * time.Second, []time.Duration{
			0, 500 * time.Millisecond, 1500 * time.Millisecond, 3500 * time.Millisecond,
			7500 * time.Millisecond, 12500 * time.Millisecond, 17500 * time.Millisecond, 20 * time.Second,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				started := time.Now()

				var reads []time.Duration

				done, err := kit.Converge(t.Context(), tc.budget, func(context.Context) (bool, error) {
					reads = append(reads, time.Since(started))
					return false, nil
				})
				if done || err != nil {
					t.Errorf("Converge = %t, %v; want false, nil", done, err)
				}

				if !slices.Equal(reads, tc.want) {
					t.Errorf("read at %v, want %v", reads, tc.want)
				}
			})
		})
	}
}

func TestConvergeErrors(t *testing.T) {
	t.Parallel()

	type answer struct {
		done bool
		err  error
	}

	for name, tc := range map[string]struct {
		answers []answer // The last one repeats.
		done    bool
		err     error
		reads   int
	}{
		"transient, then done":     {[]answer{{err: errBusy}, {done: true}}, true, nil, 2},
		"transient to the end":     {[]answer{{}, {err: errBusy}}, false, errBusy, 4},
		"transient, then not done": {[]answer{{err: errBusy}, {}}, false, nil, 4},
		"refused":                  {[]answer{{}, {err: errRefused}}, false, errRefused, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				reads := 0

				// 3 s: reads at 0, 0.5, 1.5 and 3 s.
				done, err := kit.Converge(t.Context(), 3*time.Second, func(context.Context) (bool, error) {
					a := tc.answers[min(reads, len(tc.answers)-1)]
					reads++

					return a.done, a.err
				})
				if done != tc.done || !errors.Is(err, tc.err) || reads != tc.reads {
					t.Errorf("Converge = %t, %v after %d reads; want %t, %v after %d", done, err, reads, tc.done, tc.err, tc.reads)
				}
			})
		})
	}
}

func TestConvergeStopsWithItsContext(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		started := time.Now()

		ctx, cancel := context.WithTimeout(t.Context(), 700*time.Millisecond)
		defer cancel()

		done, err := kit.Converge(ctx, time.Minute, func(context.Context) (bool, error) { return false, nil })
		if done || err == nil || !client.IsSafe(err) || !strings.Contains(err.Error(), "stopped waiting") {
			t.Errorf("Converge = %t, %v; want a safe error that says it stopped waiting", done, err)
		}

		if waited := time.Since(started); waited != 700*time.Millisecond {
			t.Errorf("stopped after %s, want 700ms", waited)
		}
	})
}

// Settle's outcome for each write error and each answer of the read-back.
func TestSettle(t *testing.T) {
	t.Parallel()

	const (
		failed   = "error: Updating DSM thing"
		unread   = "error: Reading DSM after the change"
		unshown  = "error: DSM accepted the change, but did not show it"
		tookHold = "warning: DSM reported an error, but the change took effect"
	)

	var (
		gone     = &client.APIError{Code: 408}
		lost     = &client.TransportError{Cause: client.CauseReset, Sent: true}
		readFail = errRefused
	)

	for name, tc := range map[string]struct {
		write   error
		done    bool
		readErr error
		want    []string
		polled  bool // The read-back uses the budget while DSM does not show the change.
	}{
		"accepted, shown":          {nil, true, nil, nil, false},
		"accepted, not shown":      {nil, false, nil, []string{unshown}, true},
		"accepted, unreadable":     {nil, false, readFail, []string{unread}, false},
		"refused, shown":           {errRefused, true, nil, []string{tookHold}, false},
		"refused, not shown":       {errRefused, false, nil, []string{failed}, false},
		"refused, unreadable":      {errRefused, false, readFail, []string{failed, unread}, false},
		"reply lost, shown":        {lost, true, nil, []string{tookHold}, false},
		"reply lost, not shown":    {lost, false, nil, []string{failed}, true},
		"reply lost, unreadable":   {lost, false, readFail, []string{failed, unread}, false},
		"already done, shown":      {gone, true, nil, nil, false},
		"already done, not shown":  {gone, false, nil, []string{failed}, true},
		"already done, unreadable": {gone, false, readFail, []string{failed, unread}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			synctest.Test(t, func(t *testing.T) {
				var diags diag.Diagnostics

				reads := 0

				got := kit.Settle(t.Context(), &diags, kit.Write{
					Summary: "Updating DSM thing",
					Err:     tc.write,
					Budget:  30 * time.Second,
					Done: func(context.Context) (bool, error) {
						reads++
						return tc.done, tc.readErr
					},
					AlreadyDone: func(err error) bool { return client.ErrorCode(err) == 408 },
					NotStored:   "not stored",
				})

				if want := tc.done && tc.readErr == nil; got != want {
					t.Errorf("Settle = %t, want %t", got, want)
				}

				var said []string
				for _, d := range diags {
					said = append(said, strings.ToLower(d.Severity().String())+": "+d.Summary())
				}

				if !slices.Equal(said, tc.want) {
					t.Errorf("diagnostics %v, want %v", said, tc.want)
				}

				if (reads > 1) != tc.polled {
					t.Errorf("read DSM %d times; want it polled: %t", reads, tc.polled)
				}
			})
		})
	}
}
