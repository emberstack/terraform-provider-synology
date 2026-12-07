package storage

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const dedupeGroup = "dedupe"

var (
	_ resource.ResourceWithConfigure      = (*storageDedupeScheduleResource)(nil)
	_ resource.ResourceWithIdentity       = (*storageDedupeScheduleResource)(nil)
	_ resource.ResourceWithImportState    = (*storageDedupeScheduleResource)(nil)
	_ resource.ResourceWithValidateConfig = (*storageDedupeScheduleResource)(nil)
)

// NewStorageDedupeScheduleResource returns the
// synology_storage_dedupe_schedule resource.
func NewStorageDedupeScheduleResource() resource.Resource {
	return &storageDedupeScheduleResource{}
}

type storageDedupeScheduleResource struct {
	data *kit.ProviderData
}

type dedupeModel struct {
	ID        types.String `tfsdk:"id"`
	RunWindow types.Map    `tfsdk:"run_window"`
}

func (r *storageDedupeScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_dedupe_schedule"
}

func (r *storageDedupeScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The hours in which DSM runs scheduled data deduplication on Btrfs volumes (Storage Manager > Volume > " +
			"Settings > Data deduplication > Schedule). DSM's default is weekends and weekday nights. It applies to the volumes " +
			"whose scheduled deduplication is on; that per-volume switch is not managed here. " + kit.SettingsDescription(dedupeGroup),
		Attributes: map[string]schema.Attribute{
			"id":         kit.SettingsIDAttribute(dedupeGroup),
			"run_window": runWindowAttribute("Hours deduplication may run in."),
		},
	}
}

func (r *storageDedupeScheduleResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(dedupeGroup)
}

func (r *storageDedupeScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *storageDedupeScheduleResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config dedupeModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	validateWindow(ctx, path.Root("run_window"), config.RunWindow, &resp.Diagnostics)
}

func (r *storageDedupeScheduleResource) toModel(w dsmstorage.Week, diags *diag.Diagnostics) dedupeModel {
	window, ds := weekValue(w)
	diags.Append(ds...)

	return dedupeModel{ID: types.StringValue(dedupeGroup), RunWindow: window}
}

func (r *storageDedupeScheduleResource) apply(ctx context.Context, config dedupeModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	var want *dsmstorage.Week

	if !config.RunWindow.IsNull() {
		w, ds := weekFrom(ctx, config.RunWindow)
		diags.Append(ds...)
		want = &w
	}

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmstorage.Week]{
		Kind:   "deduplication schedule",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, dedupeGroup) },
		Read:   func(ctx context.Context) (dsmstorage.Week, error) { return dsmstorage.GetDedupe(ctx, c) },
		Write: func(ctx context.Context, current dsmstorage.Week) (bool, error) {
			if want == nil || *want == current {
				return false, nil
			}

			return true, dsmstorage.SetDedupe(ctx, c, *want)
		},
		Shows: func(w dsmstorage.Week) bool { return want == nil || *want == w },
	})
	// After an error, state stays as it was (nothing, on create): DSM's read
	// would contradict the plan. The next refresh shows what DSM has.
	if !ok || diags.HasError() {
		return
	}

	diags.Append(state.Set(ctx, r.toModel(got, diags))...)
	kit.SetSettingsIdentity(ctx, identity, dedupeGroup, diags)
}

func (r *storageDedupeScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config dedupeModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageDedupeScheduleResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	w, err := dsmstorage.GetDedupe(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM deduplication schedule", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, r.toModel(w, &resp.Diagnostics))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, dedupeGroup, &resp.Diagnostics)
}

func (r *storageDedupeScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config dedupeModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *storageDedupeScheduleResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *storageDedupeScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, dedupeGroup, req, resp)
}
