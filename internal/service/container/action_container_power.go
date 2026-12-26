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
// stop) and Restart of one container. Each looks the container up in the list
// first, because DSM answers a start, stop or restart of a name no container
// has with its "busy" code, and waits until the list shows the change.

const defaultPowerTimeout = 5 * time.Minute

// powerOp is what tells the three actions apart.
type powerOp struct {
	// typeName is the action's type, without the provider's name.
	typeName string
	// description says what the action does; Schema adds what all share.
	description string
	// verb heads the error of an action that failed, and waiting names the
	// state it waits for.
	verb, waiting string
	send          func(context.Context, *client.Client, string) error
	// forceSend replaces send when the configuration sets force. Only an
	// action that has it takes force.
	forceSend func(context.Context, *client.Client, string) error
	// skip reports a container that is left as it is, because it is already
	// in the state waiting names. Nil: none is.
	skip func(dsmcontainer.Container) bool
	// done reports whether now shows the action on the container that was
	// before when it was sent.
	done func(before, now dsmcontainer.Container) bool
}

var (
	startPower = powerOp{
		typeName: "_container_start",
		description: "Starts a Docker container (Container Manager > Container > Start) and waits until DSM shows it started. A " +
			"running container is left as it is.",
		verb: "Starting", waiting: "running",
		send: dsmcontainer.StartContainer,
		skip: func(x dsmcontainer.Container) bool { return x.Running },
		done: startedSince,
	}
	stopPower = powerOp{
		typeName: "_container_stop",
		description: "Stops a Docker container (Container Manager > Container > Stop, or Force stop) and waits until DSM shows " +
			"it stopped. A stopped container is left as it is.",
		verb: "Stopping", waiting: "stopped",
		send:      dsmcontainer.StopContainer,
		forceSend: dsmcontainer.KillContainer,
		skip:      func(x dsmcontainer.Container) bool { return !x.Running },
		done:      func(_, now dsmcontainer.Container) bool { return !now.Running },
	}
	restartPower = powerOp{
		typeName: "_container_restart",
		description: "Restarts a Docker container (Container Manager > Container > Restart) and waits until DSM shows it started " +
			"again. A stopped container is started.",
		verb: "Restarting", waiting: "started again",
		send: dsmcontainer.RestartContainer,
		done: startedSince,
	}
)

// startedSince reports whether the container started after it was before. A
// container whose process exits at once may already be stopped again; its new
// start time still shows the start.
func startedSince(before, now dsmcontainer.Container) bool {
	return (now.Running && !before.Running) || laterTime(now.StartedAt, before.StartedAt)
}

var (
	_ action.ActionWithConfigure      = (*containerPowerAction)(nil)
	_ action.ActionWithValidateConfig = (*containerPowerAction)(nil)
)

// NewContainerStartAction returns the synology_container_start action.
func NewContainerStartAction() action.Action { return &containerPowerAction{op: startPower} }

// NewContainerStopAction returns the synology_container_stop action.
func NewContainerStopAction() action.Action { return &containerPowerAction{op: stopPower} }

// NewContainerRestartAction returns the synology_container_restart action.
func NewContainerRestartAction() action.Action { return &containerPowerAction{op: restartPower} }

type containerPowerAction struct {
	op   powerOp
	data *kit.ProviderData
}

// containerStopModel is the configuration of an action that takes force.
type containerStopModel struct {
	Name     types.String   `tfsdk:"name"`
	Force    types.Bool     `tfsdk:"force"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

// containerNameModel is the configuration of the others.
type containerNameModel struct {
	Name     types.String   `tfsdk:"name"`
	Timeouts timeouts.Value `tfsdk:"timeouts"`
}

func (a *containerPowerAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + a.op.typeName
}

func (a *containerPowerAction) Schema(ctx context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	attributes := map[string]schema.Attribute{
		"name": schema.StringAttribute{
			Description: "Name of the container, as Container Manager > Container lists it, such as `app-web-1` for service `web` of project `app`.",
			Required:    true,
		},
	}

	if a.op.forceSend != nil {
		attributes["force"] = schema.BoolAttribute{
			Description: "Whether to kill the container at once (SIGKILL), as Force stop does, instead of asking it to stop " +
				"(SIGTERM, then SIGKILL after Docker's grace period). Defaults to false.",
			Optional: true,
		}
	}

	resp.Schema = schema.Schema{
		Description: a.op.description + " Stopping or starting a container of a `synology_container_project` whose `running` disagrees " +
			"shows as a change of that project on its next plan. Needs Terraform 1.14 or later.",
		Attributes: attributes,
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.BlockWithOpts(ctx, timeouts.Opts{InvokeDescription: "Bounds the action, waiting for DSM included. Defaults to 5m."}),
		},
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

	if kit.Known(name) && name.ValueString() == "" {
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

	if a.op.forceSend != nil {
		var m containerStopModel
		resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
		name, force, limit = m.Name.ValueString(), m.Force.ValueBool(), m.Timeouts
	} else {
		var m containerNameModel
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
	case a.op.skip != nil && a.op.skip(before):
		resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("container %s is already %s", name, a.op.waiting)})
		return
	}

	send := a.op.send
	if force {
		send = a.op.forceSend
	}

	writeErr := send(ctx, c, name)
	if writeErr == nil {
		resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("waiting for DSM to show container %s %s", name, a.op.waiting)})
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: a.op.verb + " DSM container",
		Err:     writeErr,
		Budget:  a.data.Budget(timeLeft(ctx)),
		Done: func(ctx context.Context) (bool, error) {
			x, found, err := dsmcontainer.FindContainer(ctx, c, name)
			if err != nil || !found {
				if err == nil {
					err = kit.Problemf("DSM no longer lists container %q", name)
				}

				return false, err
			}

			return a.op.done(before, x), nil
		},
		NotStored: fmt.Sprintf("DSM does not show container %q %s.", name, a.op.waiting),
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
