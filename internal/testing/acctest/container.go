package acctest

import (
	"context"
	"errors"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
)

// buildWait bounds how long the sweep waits for a leftover project's build,
// such as one a killed test left running, before deleting it.
const buildWait = 10 * time.Minute

// ContainerProjects are Container Manager projects. A DSM without Container
// Manager has none. Their folders live in shared folders, so Shares sweeps
// them first.
var ContainerProjects = Kind{
	Name: "container project",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		names, err := dsmcontainer.Names(ctx, c)

		var unsupported *client.UnsupportedAPIError
		if errors.As(err, &unsupported) {
			return nil, nil
		}

		return names, err
	},
	// DSM refuses to delete a project while it builds (CodeBusy).
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		for deadline := time.Now().Add(buildWait); ; {
			p, found, err := dsmcontainer.Find(ctx, c, name)
			if err != nil || !found {
				return err
			}

			err = dsmcontainer.Delete(ctx, c, p.ID)
			if client.ErrorCode(err) != dsmcontainer.CodeBusy || time.Now().After(deadline) {
				return err
			}

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(5 * time.Second):
			}
		}
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmcontainer.Find(ctx, c, name)
		return found, err
	},
}
