package container

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/action/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// The actions synology_container_start, synology_container_stop and
// synology_container_restart: Container Manager's Start, Stop (and Force
// stop) and Restart of one container. Each reads the container from the
// list first, never from get, which answers "busy" for a name that does not
// exist, and waits until the list shows the change.

const defaultPowerTimeout = 5 * time.Minute

type powerOp int

const (
	opStart powerOp = iota
	opStop
	opRestart
)

var (
	_ action.ActionWithConfigure      = (*containerPowerAction)(nil)
	_ action.ActionWithValidateConfig = (*containerPowerAction)(nil)
)

// NewContainerStartAction returns the synology_container_start action.
func NewContainerStartAction() action.Action { return &containerPowerAction{op: opStart} }

// NewContainerStopAction returns the synology_container_stop action.
func NewContainerStopAction() action.Action { return &containerPowerAction{op: opStop} }

// NewContainerRestartAction returns the synology_container_restart action.
func NewContainerRestartAction() action.Action { return &containerPowerAction{op: opRestart} }

type containerPowerAction struct {
	op   powerOp
	data *kit.ProviderData
}

type containerPowerModel struct {
	Name     types.String   `tfsdk:"name"`
	Force    types.Bool     `tfsdk:"force"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

type containerStartModel struct {
	Name     types.String   `tfsdk:"name"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (a *containerPowerAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + map[powerOp]string{opStart: "_container_start", opStop: "_container_stop", opRestart: "_container_restart"}[a.op]
}

func (a *containerPowerAction) Schema(ctx context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	name := schema.StringAttribute{
		Description: "Name of the container, as Container Manager > Container lists it, such as `app-web-1` for service `web` of project `app`.",
		Required:    true,
	}

	after := " Stopping or starting a container of a `synology_container_project` whose `running` disagrees shows as a change of " +
		"that project on its next plan. Containers a DSM package runs are refused. Needs Terraform 1.14 or later."

	blocks := map[string]schema.Block{
		"timeouts": timeouts.BlockWithOpts(ctx, timeouts.Opts{InvokeDescription: "Bounds the action, waiting for DSM included. Defaults to 5m."}),
	}

	switch a.op {
	case opStart:
		resp.Schema = schema.Schema{
			Description: "Starts a Docker container (Container Manager > Container > Start) and waits until DSM shows it started. A " +
				"running container is left as it is." + after,
			Attributes: map[string]schema.Attribute{"name": name},
			Blocks:     blocks,
		}
	case opStop:
		resp.Schema = schema.Schema{
			Description: "Stops a Docker container (Container Manager > Container > Stop, or Force stop) and waits until DSM shows " +
				"it stopped. A stopped container is left as it is." + after,
			Attributes: map[string]schema.Attribute{
				"name": name,
				"force": schema.BoolAttribute{
					Description: "Whether to kill the container at once (SIGKILL), as Force stop does, instead of asking it to stop " +
						"(SIGTERM, then SIGKILL after Docker's grace period). Defaults to false.",
					Optional: true,
				},
			},
			Blocks: blocks,
		}
	default:
		resp.Schema = schema.Schema{
			Description: "Restarts a running Docker container (Container Manager > Container > Restart) and waits until DSM shows " +
				"it started again. A stopped container is refused: use synology_container_start." + after,
			Attributes: map[string]schema.Attribute{"name": name},
			Blocks:     blocks,
		}
	}
}

func (a *containerPowerAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	a.data = data
}

func (a *containerPowerAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var name types.String

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, tfpath.Root("name"), &name)...)

	if known(name) && name.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Missing container name", "Set name to the container's name.")
	}
}

// config reads the action's configuration: the name, force, and the timeout.
func (a *containerPowerAction) config(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) (string, bool, time.Duration) {
	var (
		name  string
		force bool
		limit timeouts.Value
	)

	if a.op == opStop {
		var m containerPowerModel
		resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
		name, force, limit = m.Name.ValueString(), m.Force.ValueBool(), m.Timeouts
	} else {
		var m containerStartModel
		resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
		name, limit = m.Name.ValueString(), m.Timeouts
	}

	timeout, diags := limit.Invoke(ctx, defaultPowerTimeout)
	resp.Diagnostics.Append(diags...)

	return name, force, timeout
}

func (a *containerPowerAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	name, force, timeout := a.config(ctx, req, resp)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := a.data.Client

	before, found, err := dsmcontainer.FindContainer(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM containers", err)
		return
	case !found:
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "No such container", fmt.Sprintf("DSM lists no container named %q.", name))
		return
	case before.IsPackage:
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container belongs to a package",
			fmt.Sprintf("A DSM package runs container %q and manages it; Container Manager does not let anyone start or stop it.", name))
		return
	}

	var (
		verb, waiting string
		send          func(context.Context, *client.Client, string) error
		done          func(dsmcontainer.Container) bool
	)

	startedAfter := func(x dsmcontainer.Container) bool {
		return x.Running && x.StartedAt != before.StartedAt && laterTime(x.StartedAt, before.StartedAt)
	}

	switch a.op {
	case opStart:
		if before.Running {
			resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("container %s is already running", name)})
			return
		}

		verb, waiting, send = "Starting", "running", dsmcontainer.StartContainer
		// A container whose process exits at once may already be stopped
		// again; a new start time still shows it started.
		done = func(x dsmcontainer.Container) bool {
			return x.Running || (x.StartedAt != before.StartedAt && laterTime(x.StartedAt, before.StartedAt))
		}
	case opStop:
		if !before.Running {
			resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("container %s is already stopped", name)})
			return
		}

		verb, waiting, send = "Stopping", "stopped", dsmcontainer.StopContainer
		if force {
			send = dsmcontainer.KillContainer
		}

		done = func(x dsmcontainer.Container) bool { return !x.Running }
	default:
		if !before.Running {
			resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container is not running",
				fmt.Sprintf("Container %q is stopped; Container Manager offers Restart only for running containers. Use synology_container_start.", name))
			return
		}

		verb, waiting, send, done = "Restarting", "started again", dsmcontainer.RestartContainer, startedAfter
	}

	writeErr := send(ctx, c, name)
	if writeErr == nil {
		resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("waiting for DSM to show container %s %s", name, waiting)})
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: verb + " DSM container",
		Err:     writeErr,
		Budget:  a.data.Budget(time.Until(deadline(ctx))),
		Done: func(ctx context.Context) (bool, error) {
			x, found, err := dsmcontainer.FindContainer(ctx, c, name)
			if err != nil || !found {
				if err == nil {
					err = kit.Problemf("DSM no longer lists container %q", name)
				}

				return false, err
			}

			return done(x), nil
		},
		NotStored: fmt.Sprintf("DSM does not show container %q %s.", name, waiting),
	})
}

// laterTime reports whether RFC 3339 time a is after b; a time that does not
// parse counts as later when it differs.
func laterTime(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)

	if errA != nil || errB != nil {
		return a != b
	}

	return ta.After(tb)
}
