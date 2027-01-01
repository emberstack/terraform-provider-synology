package acctest

import (
	"context"
	"errors"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
)

// SmartTestTasks are Storage Manager's drive test tasks. A name stands for
// every task that has it: Delete removes each, and Find reports any left.
var SmartTestTasks = Kind{
	Name: "test task",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		tasks, err := dsmstorage.SmartTests(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(tasks))
		for _, t := range tasks {
			names = append(names, t.Name)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		tasks, err := dsmstorage.SmartTestsNamed(ctx, c, name)
		if err != nil {
			return err
		}

		var errs []error

		for _, t := range tasks {
			errs = append(errs, dsmstorage.DeleteSmartTest(ctx, c, t.ID))
		}

		return errors.Join(errs...)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		tasks, err := dsmstorage.SmartTestsNamed(ctx, c, name)
		return len(tasks) > 0, err
	},
}
