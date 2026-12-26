package container

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Create creates the project name in the folder sharePath with the compose
// content, without building it. DSM writes content to the compose file the
// folder already has, or to compose.yaml.
func Create(ctx context.Context, c *client.Client, name, sharePath, content string) (Project, error) {
	var data dsm.Object

	err := c.Call(ctx, MethodCreate, client.Params{
		"name":                  name,
		"share_path":            sharePath,
		"content":               content,
		"enable_service_portal": false,
	}, &data)
	if err != nil {
		return Project{}, err
	}

	return decode(c, MethodCreate, data)
}

// Update rewrites the project's compose file with content. It does not
// rebuild.
func Update(ctx context.Context, c *client.Client, id, content string) error {
	return c.Call(ctx, MethodUpdate, client.Params{"id": id, "content": content}, nil)
}

// Build pulls the project's images and runs compose up, and returns compose's
// output. A failed build answers CodeBuildFailed.
func Build(ctx context.Context, c *client.Client, id string) (string, error) {
	return runCompose(ctx, c, MethodBuild, id)
}

// Start starts the project's containers. A project without containers
// answers CodeStartFailed.
func Start(ctx context.Context, c *client.Client, id string) (string, error) {
	return runCompose(ctx, c, MethodStart, id)
}

// Stop stops the project's containers.
func Stop(ctx context.Context, c *client.Client, id string) (string, error) {
	return runCompose(ctx, c, MethodStop, id)
}

// Delete deletes the project, its containers and networks. The folder and
// compose file stay.
func Delete(ctx context.Context, c *client.Client, id string) error {
	return c.Call(ctx, MethodDelete, client.Params{"id": id}, nil)
}

// runCompose sends m, a build, start or stop, and returns compose's output.
func runCompose(ctx context.Context, c *client.Client, m client.Method, id string) (string, error) {
	var data json.RawMessage

	if err := c.Call(ctx, m, client.Params{"id": id}, &data); err != nil {
		return "", err
	}

	return decodeLog(m, data)
}
