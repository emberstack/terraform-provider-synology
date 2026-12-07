package speedlimit

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmspeedlimit "github.com/emberstack/terraform-provider-synology/internal/dsm/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*speedLimitServiceResource)(nil)
	_ resource.ResourceWithImportState    = (*speedLimitServiceResource)(nil)
	_ resource.ResourceWithIdentity       = (*speedLimitServiceResource)(nil)
	_ resource.ResourceWithValidateConfig = (*speedLimitServiceResource)(nil)
)

// NewSpeedLimitServiceResource returns the synology_speed_limit_service
// resource.
func NewSpeedLimitServiceResource() resource.Resource {
	return &speedLimitServiceResource{}
}

type speedLimitServiceResource struct {
	data *kit.ProviderData
}

type speedLimitServiceResourceModel struct {
	ID       types.String `tfsdk:"id"`
	Service  types.String `tfsdk:"service"`
	Policy   types.String `tfsdk:"policy"`
	Schedule types.String `tfsdk:"schedule"`
}

func (r *speedLimitServiceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_speed_limit_service"
}

func (r *speedLimitServiceResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The speed-limit switch of one file service, which DSM keeps once per service (for FTP: Control Panel > File " +
			"Services > FTP > Speed Limit). The limits of `synology_speed_limit` apply only while it is `enabled`, or as " +
			"`schedule` sets while it is `scheduled`. A setting left unset is not managed: Terraform shows what DSM has and never changes " +
			"it. Import with the service as the ID, such as `FTP`. Destroying the resource leaves DSM's settings as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The service.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"service": schema.StringAttribute{
				Description:   "`FileStation`, `FTP` or `NetworkBackup` (rsync).",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"policy": schema.StringAttribute{
				Description:   "`enabled` applies the limits at all times, `scheduled` by `schedule`, `disabled` never.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
			"schedule": schema.StringAttribute{
				Description:   "For `scheduled`: 168 digits, one per hour of the week, as DSM's schedule editor stores them.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
		},
	}
}

func (r *speedLimitServiceResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			kit.SettingsIdentityAttribute: identityschema.StringAttribute{
				Description:       "The service: `FileStation`, `FTP` or `NetworkBackup`.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *speedLimitServiceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *speedLimitServiceResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config speedLimitServiceResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Service; !v.IsNull() && !v.IsUnknown() && !slices.Contains(dsmspeedlimit.Protocols, v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("service"), "Invalid service",
			fmt.Sprintf("service must be one of %s; got %q.", strings.Join(dsmspeedlimit.Protocols, ", "), v.ValueString()))
	}

	if v := config.Policy; !v.IsNull() && !v.IsUnknown() && !slices.Contains([]string{dsmspeedlimit.PolicyEnabled, dsmspeedlimit.PolicyScheduled, dsmspeedlimit.PolicyDisabled}, v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("policy"), "Invalid policy", fmt.Sprintf("policy must be enabled, scheduled or disabled; got %q.", v.ValueString()))
	}

	if v := config.Schedule; !v.IsNull() && !v.IsUnknown() && !schedulePattern.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("schedule"), "Invalid schedule", "schedule must be 168 digits from 0 to 2, one per hour of the week.")
	}
}

func (r *speedLimitServiceResource) apply(ctx context.Context, config speedLimitServiceResourceModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client
	service := config.Service.ValueString()

	shows := func(s dsmspeedlimit.Service) bool {
		return (config.Policy.IsNull() || s.Policy == config.Policy.ValueString()) && (config.Schedule.IsNull() || s.Schedule == config.Schedule.ValueString())
	}

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmspeedlimit.Service]{
		Kind:   service + " speed-limit switch",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, "SYNO.Core.BandwidthControl.Protocol:"+service) },
		Read: func(ctx context.Context) (dsmspeedlimit.Service, error) {
			return dsmspeedlimit.ProtocolGet(ctx, c, service)
		},
		Write: func(ctx context.Context, current dsmspeedlimit.Service) (bool, error) {
			if shows(current) {
				return false, nil
			}

			// set wants both values: the configured ones over what DSM has.
			write := current
			if !config.Policy.IsNull() {
				write.Policy = config.Policy.ValueString()
			}

			if !config.Schedule.IsNull() {
				write.Schedule = config.Schedule.ValueString()
			}

			return true, dsmspeedlimit.ProtocolSet(ctx, c, service, write)
		},
		Shows: shows,
	})
	if !ok {
		return
	}

	setServiceState(ctx, state, identity, service, got, diags)
}

func setServiceState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, service string, s dsmspeedlimit.Service, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, speedLimitServiceResourceModel{
		ID:       types.StringValue(service),
		Service:  types.StringValue(service),
		Policy:   types.StringValue(s.Policy),
		Schedule: types.StringValue(s.Schedule),
	})...)
	kit.SetSettingsIdentity(ctx, identity, service, diags)
}

func (r *speedLimitServiceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config speedLimitServiceResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *speedLimitServiceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state speedLimitServiceResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	service := state.Service.ValueString()
	if service == "" {
		service = state.ID.ValueString()
	}

	s, err := dsmspeedlimit.ProtocolGet(ctx, r.data.Client, service)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+service+" speed-limit switch", err)
		return
	}

	setServiceState(ctx, &resp.State, resp.Identity, service, s, &resp.Diagnostics)
}

func (r *speedLimitServiceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config speedLimitServiceResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's settings as they are.
func (r *speedLimitServiceResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

// ImportState takes the service as the ID or identity: DSM keeps one switch
// per service.
func (r *speedLimitServiceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID
	if id == "" && req.Identity != nil {
		var v types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root(kit.SettingsIdentityAttribute), &v)...)
		if resp.Diagnostics.HasError() {
			return
		}

		id = v.ValueString()
	}

	if !slices.Contains(dsmspeedlimit.Protocols, id) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID is the service, one of %s; got %q.", strings.Join(dsmspeedlimit.Protocols, ", "), id))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(id))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), types.StringValue(id))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, id, &resp.Diagnostics)
}
