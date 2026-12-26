package storage

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const reclaimGroup = "space-reclamation"

var (
	_ resource.ResourceWithConfigure      = (*storageSpaceReclamationScheduleResource)(nil)
	_ resource.ResourceWithIdentity       = (*storageSpaceReclamationScheduleResource)(nil)
	_ resource.ResourceWithImportState    = (*storageSpaceReclamationScheduleResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*storageSpaceReclamationScheduleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*storageSpaceReclamationScheduleResource)(nil)
)

// NewStorageSpaceReclamationScheduleResource returns the
// synology_storage_space_reclamation_schedule resource.
func NewStorageSpaceReclamationScheduleResource() resource.Resource {
	return &storageSpaceReclamationScheduleResource{}
}

type storageSpaceReclamationScheduleResource struct {
	data *kit.ProviderData
}

type storageSpaceReclamationScheduleResourceModel struct {
	ID           types.String `tfsdk:"id"`
	LimitRunTime types.Bool   `tfsdk:"limit_run_time"`
	RunWindow    types.Map    `tfsdk:"run_window"`
}

func (r *storageSpaceReclamationScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_space_reclamation_schedule"
}

func (r *storageSpaceReclamationScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "When DSM reclaims the space of deleted files and snapshots on Btrfs volumes (Storage Manager > Storage > " +
			"Global Settings > Space Reclamation Schedule). DSM's default is any time. " + kit.SettingsDescription(reclaimGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(reclaimGroup),
			"limit_run_time": schema.BoolAttribute{
				Description:   "Whether reclamation runs only in the hours of `run_window`, pausing outside them. False lets it run any time.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"run_window": runWindowAttribute("Hours space reclamation may run in while `limit_run_time` is true."),
		},
	}
}

func (r *storageSpaceReclamationScheduleResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(reclaimGroup)
}

func (r *storageSpaceReclamationScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *storageSpaceReclamationScheduleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config storageSpaceReclamationScheduleResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateWindow(ctx, path.Root("run_window"), config.RunWindow, &resp.Diagnostics)
}

// ModifyPlan plans the setting the configuration leaves unset as unknown when
// a write is due: the apply's read-back shows what DSM has then, which may
// have changed since the plan.
func (r *storageSpaceReclamationScheduleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	var plan, config storageSpaceReclamationScheduleResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if config.LimitRunTime.IsNull() {
		plan.LimitRunTime = types.BoolUnknown()
	}

	if config.RunWindow.IsNull() {
		plan.RunWindow = types.MapUnknown(hoursSetType)
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func (r *storageSpaceReclamationScheduleResource) toModel(rc dsmstorage.Reclaim, diags *diag.Diagnostics) storageSpaceReclamationScheduleResourceModel {
	window, ds := weekValue(rc.Hours)
	diags.Append(ds...)

	return storageSpaceReclamationScheduleResourceModel{
		ID:           types.StringValue(reclaimGroup),
		LimitRunTime: types.BoolValue(rc.RunTimeOption == dsmstorage.RunSettingTime),
		RunWindow:    window,
	}
}

func (r *storageSpaceReclamationScheduleResource) apply(ctx context.Context, config storageSpaceReclamationScheduleResourceModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	var want dsmstorage.Reclaim

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmstorage.Reclaim]{
		Kind:   "space reclamation schedule",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, dsmstorage.Lock) },
		Read:   func(ctx context.Context) (dsmstorage.Reclaim, error) { return dsmstorage.GetReclaim(ctx, c) },
		Write: func(ctx context.Context, current dsmstorage.Reclaim) (bool, error) {
			want = current

			if !config.LimitRunTime.IsNull() {
				want.RunTimeOption = dsmstorage.RunAllTime
				if config.LimitRunTime.ValueBool() {
					want.RunTimeOption = dsmstorage.RunSettingTime
				}
			}

			if !config.RunWindow.IsNull() {
				hours, ds := weekFrom(ctx, config.RunWindow)
				diags.Append(ds...)
				want.Hours = hours
			}

			if diags.HasError() || want == current {
				return false, nil
			}

			return true, dsmstorage.SetReclaim(ctx, c, want)
		},
		Shows: func(rc dsmstorage.Reclaim) bool { return rc == want },
	})

	// After an error, state stays as it was (nothing, on create). The next
	// refresh shows what DSM has.
	if !ok || diags.HasError() {
		return
	}

	diags.Append(state.Set(ctx, r.toModel(got, diags))...)
	kit.SetSettingsIdentity(ctx, identity, reclaimGroup, diags)
}

func (r *storageSpaceReclamationScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config storageSpaceReclamationScheduleResourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageSpaceReclamationScheduleResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	rc, err := dsmstorage.GetReclaim(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM space reclamation schedule", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, r.toModel(rc, &resp.Diagnostics))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, reclaimGroup, &resp.Diagnostics)
}

func (r *storageSpaceReclamationScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config storageSpaceReclamationScheduleResourceModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageSpaceReclamationScheduleResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *storageSpaceReclamationScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, reclaimGroup, req, resp)
}
