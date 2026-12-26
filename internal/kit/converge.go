package kit

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Converge polls check until it reports done, fails, or budget runs out. DSM
// sometimes acknowledges a write before a read shows it, so a write is
// confirmed by reading DSM back. It waits 0.5, 1, 2 and 4 s, then 5 s each
// time, checks once more when the budget ends, and returns false when that
// check is not done either. A transient read error
// (client.Transient) is tried again within the budget and returned only if it
// is the last answer; any other error ends the wait. A budget of zero checks
// once.
func Converge(ctx context.Context, budget time.Duration, check func(context.Context) (bool, error)) (bool, error) {
	deadline := time.Now().Add(budget)
	waits := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}

	for attempt := 0; ; attempt++ {
		done, err := check(ctx)
		if done || (err != nil && !client.Transient(err)) {
			return done, err
		}

		left := time.Until(deadline)
		if left <= 0 {
			return false, err
		}

		wait := 5 * time.Second
		if attempt < len(waits) {
			wait = waits[attempt]
		}

		select {
		case <-ctx.Done():
			return false, Problemf("stopped waiting for DSM to show the change: %s", ctx.Err())
		case <-time.After(min(wait, left)):
		}
	}
}

// Write is a write that was sent and is now confirmed by reading DSM back.
type Write struct {
	// Summary heads the diagnostic when the write failed, such as "Updating
	// DSM group".
	Summary string
	// Err is the write's error, or nil.
	Err error
	// Budget bounds the read-back.
	Budget time.Duration
	// Done reads DSM and reports whether it shows the change.
	Done func(context.Context) (bool, error)
	// AlreadyDone reports a write error that means DSM was already in the
	// wanted state, such as "no such object" for a delete. Optional.
	AlreadyDone func(error) bool
	// NotStored is the detail when DSM accepted the write but never showed
	// it.
	NotStored string
}

// Settle confirms w and reports the outcome in diags. It returns true when DSM
// shows the change. A write DSM refused is read back once, not polled: DSM
// did nothing, unless the change was already there.
func Settle(ctx context.Context, diags *diag.Diagnostics, w Write) bool {
	already := w.Err != nil && w.AlreadyDone != nil && w.AlreadyDone(w.Err)

	budget := w.Budget
	if w.Err != nil && !already && !client.OutcomeUnknown(w.Err) {
		budget = 0
	}

	done, err := Converge(ctx, budget, w.Done)

	switch {
	case err != nil:
		if w.Err != nil {
			AddError(diags, w.Summary, w.Err)
		}

		AddError(diags, "Reading DSM after the change", err)
	case w.Err != nil && done && already:
	case w.Err != nil && done:
		AddWarning(diags, "DSM reported an error, but the change took effect", w.Err)
	case w.Err != nil:
		AddError(diags, w.Summary, w.Err)
	case !done:
		diags.AddError("DSM accepted the change, but did not show it", w.NotStored)
	}

	return err == nil && done
}
