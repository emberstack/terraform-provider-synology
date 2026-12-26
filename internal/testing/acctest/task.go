package acctest

import (
	"context"
	"errors"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmtask "github.com/emberstack/terraform-provider-synology/internal/dsm/task"
)

// ScheduledTasks are Task Scheduler's scheduled tasks. DSM does not keep
// their names unique, so a name stands for every task that has it: Delete
// removes each, and Find reports any left.
var ScheduledTasks = Kind{
	Name: "scheduled task",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		tasks, err := dsmtask.List(ctx, c)
		if err != nil {
			return nil, err
		}

		var names []string

		for _, t := range tasks {
			if !t.Triggered() && t.ID != nil {
				names = append(names, t.Name)
			}
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		tasks, err := dsmtask.ScheduledNamed(ctx, c, name)
		if err != nil {
			return err
		}

		var errs []error

		for _, t := range tasks {
			errs = append(errs, dsmtask.DeleteScheduled(ctx, c, *t.ID, dsmtask.RealOwnerOf(t)))
		}

		return errors.Join(errs...)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		tasks, err := dsmtask.ScheduledNamed(ctx, c, name)
		return len(tasks) > 0, err
	},
}

// TriggeredTasks are Task Scheduler's tasks triggered by boot or shutdown,
// keyed by name.
var TriggeredTasks = Kind{
	Name:   "triggered task",
	Names:  dsmtask.TriggeredNames,
	Delete: dsmtask.DeleteTriggered,
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmtask.FindTriggered(ctx, c, name)
		return found, err
	},
}
