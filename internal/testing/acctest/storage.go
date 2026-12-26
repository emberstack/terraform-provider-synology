package acctest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
)

// scrubbingSettings is the writable part of the data scrubbing schedule.
type scrubbingSettings struct {
	Plan  dsmstorage.ScrubbingPlan
	Order []string
}

func readScrubbing(ctx context.Context, c *client.Client) (scrubbingSettings, error) {
	s, err := dsmstorage.GetScrubbing(ctx, c)

	return scrubbingSettings{
		Plan: dsmstorage.ScrubbingPlan{
			StartTime: s.StartTime, Hours: s.Hours, Interval: s.Interval, Enabled: s.Enabled, RunTimeOption: s.RunTimeOption,
		},
		Order: s.Order,
	}, err
}

// ScrubbingSnapshot restores the data scrubbing schedule when the test ends,
// except the next run DSM had planned. A malformed schedule that a killed run
// left on is turned off first, so that it does not become the snapshot.
func ScrubbingSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	cleared, err := clearScrubbingLeftover(context.Background(), c)
	if err != nil {
		t.Fatalf("turning off the malformed scrubbing schedule an earlier run left on: %v", err)
	}

	if cleared {
		t.Log("turned off the malformed scrubbing schedule an earlier run left on")
	}

	SettingsSnapshot(t, func(ctx context.Context) (scrubbingSettings, error) {
		return readScrubbing(ctx, c)
	}, func(ctx context.Context, s scrubbingSettings) error {
		spaces, err := dsmstorage.ScrubbingSpaces(ctx, c)
		if err != nil {
			return err
		}

		return errors.Join(dsmstorage.SetScrubbingSpaces(ctx, c, spaces, s.Order), restoreScrubbing(ctx, c, s.Plan))
	})
}

// malformedScrubbing reports whether p is on without an interval or a start
// time, or limited to hours of which it has none. Storage Manager never writes
// such a plan; the storage contract does. Without a limit the hours do not
// count: DSM keeps them from an earlier plan.
func malformedScrubbing(p dsmstorage.ScrubbingPlan) bool {
	noHours := p.RunTimeOption == dsmstorage.RunSettingTime && p.Hours == (dsmstorage.Week{})

	return p.Enabled && (p.Interval == 0 || p.StartTime == 0 || noHours)
}

// clearScrubbingLeftover turns the schedule off if its plan is malformed, and
// reports whether it did. The contract also takes every space out of the
// schedule while such a plan is on, and DSM answers 117 when that empty order
// is written back to a schedule without an interval, as one that is off is. So
// an empty order becomes every space, before the schedule goes off: with the
// schedule on, DSM plans a run when the order changes, and turning it off
// clears that run.
func clearScrubbingLeftover(ctx context.Context, c *client.Client) (bool, error) {
	s, err := readScrubbing(ctx, c)
	if err != nil || !malformedScrubbing(s.Plan) {
		return false, err
	}

	var orderErr error
	if len(s.Order) == 0 {
		orderErr = scheduleEverySpace(ctx, c)
	}

	off := s.Plan
	off.Enabled = false

	if err := errors.Join(orderErr, dsmstorage.SetScrubbingPlan(ctx, c, off)); err != nil {
		return false, err
	}

	s, err = readScrubbing(ctx, c)
	if err != nil {
		return false, err
	}

	if s.Plan.Enabled {
		return false, errors.New("DSM still shows the schedule on")
	}

	return true, nil
}

// scheduleEverySpace puts every space DSM can scrub in the schedule.
func scheduleEverySpace(ctx context.Context, c *client.Client) error {
	spaces, err := dsmstorage.ScrubbingSpaces(ctx, c)
	if err != nil {
		return err
	}

	order := make([]string, 0, len(spaces))
	for _, s := range spaces {
		order = append(order, s.Path)
	}

	return dsmstorage.SetScrubbingSpaces(ctx, c, spaces, order)
}

// restoreScrubbing writes back a plan read earlier. It never plans a run
// (NewSchedule false), so a past start time cannot start a scrub. DSM keeps a
// plan's hours only while the schedule is on, so a plan that was off is
// written on first, then off, which also clears its interval, start time and
// run-time option, as DSM had them.
func restoreScrubbing(ctx context.Context, c *client.Client, p dsmstorage.ScrubbingPlan) error {
	p.NewSchedule = false

	if p.Enabled {
		return dsmstorage.SetScrubbingPlan(ctx, c, p)
	}

	on := dsmstorage.ScrubbingPlan{
		StartTime: time.Now().AddDate(1, 0, 0).Unix(), Hours: p.Hours, Interval: 1, Enabled: true, RunTimeOption: dsmstorage.RunSettingTime,
	}
	if err := dsmstorage.SetScrubbingPlan(ctx, c, on); err != nil {
		return err
	}

	return dsmstorage.SetScrubbingPlan(ctx, c, p)
}
