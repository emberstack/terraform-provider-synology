package container

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Container is one Docker container as Container Manager lists it.
type Container struct {
	ID   string
	Name string
	// Image is the image reference the container was made from, such as
	// alpine:3.20; ImageID is the image's id.
	Image   string
	ImageID string
	// Running is Docker's State.Running.
	Running bool
	// StartedAt is Docker's State.StartedAt, an RFC 3339 time that changes
	// on every start and restart.
	StartedAt string
	// Status is Docker's State.Status, such as running, exited or created.
	Status string
	// IsPackage marks a container a DSM package runs. Container Manager's UI
	// offers no power buttons for it; what the API answers to a start, stop or
	// restart of one is not recorded.
	IsPackage bool
	// Project is the compose project the container belongs to, or "".
	Project string
}

// Containers returns every container, compose-made ones included, sorted by
// name. The list must be complete: absence is decided from it, never from the
// answer to a start, stop, restart or signal, which is 117 (busy) for a name
// that does not exist.
func Containers(ctx context.Context, c *client.Client) ([]Container, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodContainerList, client.Params{"limit": -1, "offset": 0, "type": "all"}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodContainerList, data, "containers")
	if err != nil {
		return nil, err
	}

	out := make([]Container, 0, len(items))

	for _, o := range items {
		id, name := o.String("id"), o.String("name")
		if id == nil || *id == "" || name == nil || *name == "" {
			return nil, unexpected(MethodContainerList, "a container lacks its id or name")
		}

		var state struct {
			Running   *bool   `json:"Running"`
			StartedAt *string `json:"StartedAt"`
			Status    *string `json:"Status"`
		}

		var labels map[string]string

		if raw, ok := o["State"]; ok {
			_ = json.Unmarshal(raw, &state)
		}

		if raw, ok := o["Labels"]; ok {
			_ = json.Unmarshal(raw, &labels)
		}

		if state.Running == nil {
			return nil, unexpected(MethodContainerList, "a container lacks its state")
		}

		image := o.String("image")
		if image == nil {
			image = o.String("Image")
		}

		out = append(out, Container{
			ID: *id, Name: *name, Image: dsm.Deref(image), ImageID: dsm.Deref(o.String("ImageID")),
			Running: *state.Running, StartedAt: dsm.Deref(state.StartedAt), Status: dsm.Deref(state.Status),
			IsPackage: dsm.IsTrue(o.Bool("is_package")), Project: labels["com.docker.compose.project"],
		})
	}

	slices.SortFunc(out, func(a, b Container) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// FindContainer returns the container named exactly name, or found=false.
func FindContainer(ctx context.Context, c *client.Client, name string) (Container, bool, error) {
	containers, err := Containers(ctx, c)
	if err != nil {
		return Container{}, false, err
	}

	for _, x := range containers {
		if x.Name == name {
			return x, true, nil
		}
	}

	return Container{}, false, nil
}

// StartContainer starts the container named name.
func StartContainer(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodContainerStart, client.Params{"name": name}, nil)
}

// StopContainer stops the container named name, as docker stop does: Docker
// sends SIGTERM, and SIGKILL after its grace period.
func StopContainer(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodContainerStop, client.Params{"name": name}, nil)
}

// KillContainer sends SIGKILL to the container named name: Container
// Manager's Force stop.
func KillContainer(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodContainerSignal, client.Params{"name": name, "signal": 9}, nil)
}

// RestartContainer restarts the container named name.
func RestartContainer(ctx context.Context, c *client.Client, name string) error {
	return c.Call(ctx, MethodContainerRestart, client.Params{"name": name}, nil)
}
