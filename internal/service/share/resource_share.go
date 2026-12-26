// Package share holds the shared-folder resources, data sources and actions:
// synology_share, synology_share_permissions, their data sources,
// synology_shares, synology_share_snapshots, and the recycle-bin and
// permission-report actions.
package share

import (
	"context"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a shared
// folder write; they are slower than user and group writes.
const readBackBudget = 60 * time.Second

// taskTimeout is the default bound on waiting for DSM to finish applying a
// setting it applies in the background, such as a copy-on-write change.
const taskTimeout = 10 * time.Minute

var (
	_ resource.ResourceWithConfigure      = (*shareResource)(nil)
	_ resource.ResourceWithImportState    = (*shareResource)(nil)
	_ resource.ResourceWithIdentity       = (*shareResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*shareResource)(nil)
	_ resource.ResourceWithValidateConfig = (*shareResource)(nil)
)

// NewShareResource returns the synology_share resource.
func NewShareResource() resource.Resource {
	return &shareResource{}
}

type shareResource struct {
	data *kit.ProviderData
}

type shareResourceModel struct {
	ID                  types.String   `tfsdk:"id"`
	Name                types.String   `tfsdk:"name"`
	Volume              types.String   `tfsdk:"volume"`
	Description         types.String   `tfsdk:"description"`
	Hidden              types.Bool     `tfsdk:"hidden"`
	RecycleBin          types.Bool     `tfsdk:"recycle_bin"`
	RecycleBinAdminOnly types.Bool     `tfsdk:"recycle_bin_admin_only"`
	DeletionProtection  types.Bool     `tfsdk:"deletion_protection"`
	UUID                types.String   `tfsdk:"uuid"`
	HideUnreadable      types.Bool     `tfsdk:"hide_unreadable"`
	CopyOnWrite         types.Bool     `tfsdk:"copy_on_write"`
	Compression         types.Bool     `tfsdk:"compression"`
	QuotaMB             types.Int64    `tfsdk:"quota_mb"`
	Timeouts            timeouts.Value `tfsdk:"timeouts"`
}

type shareIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *shareResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share"
}

func (r *shareResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A shared folder (Control Panel > Shared Folder). Creating refuses a shared folder that already exists: import it " +
			"instead. Settings the provider does not manage, such as encryption, WORM or snapshots, are left as they are.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The shared folder name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Shared folder name. Changing it is refused: replacing a shared folder would delete its data.",
				Required:    true,
			},
			"volume": schema.StringAttribute{
				Description: "Volume the shared folder lives on, such as `/volume1`. Changing it is refused: moving a shared folder is not supported. " +
					"The plan fails when the volume does not exist or cannot be written.",
				Required: true,
			},
			"description": schema.StringAttribute{
				Description: "Description, up to 64 characters. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"hidden": schema.BoolAttribute{
				Description: "Hide the shared folder in My Network Places. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"recycle_bin": schema.BoolAttribute{
				Description: "Enable the recycle bin. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"recycle_bin_admin_only": schema.BoolAttribute{
				Description: "Restrict the recycle bin to administrators. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the shared folder and everything in it. If a protected shared folder " +
					"disappears from DSM, for example while its volume is degraded, it stays in state and plans fail until it is back or the " +
					"configuration picks a way out. Defaults to true.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"uuid": schema.StringAttribute{
				Description:   "UUID DSM assigned. The provider refuses to change or delete a shared folder whose UUID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"hide_unreadable": schema.BoolAttribute{
				Description: "Hide subfolders and files from users who have no permission to read them. Managed only when set: left " +
					"out, DSM's value is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"copy_on_write": schema.BoolAttribute{
				Description: "Enable data checksum for advanced data integrity, with copy-on-write. Turning it on needs a btrfs volume. " +
					"DSM applies a change on an existing shared folder by rewriting the folder as a background task, which the apply waits " +
					"for within its timeout. Managed only when set: left out, DSM creates shared folders with it on, and an existing one's " +
					"value is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"compression": schema.BoolAttribute{
				Description: "Enable file compression. Turning it on needs a btrfs volume and `copy_on_write`. DSM applies a change on an " +
					"existing shared folder as a background task, which the apply waits for within its timeout. Managed only when set: " +
					"left out, DSM's value is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"quota_mb": schema.Int64Attribute{
				Description: "Shared-folder quota in MB (1 GB = 1024 MB); 0 removes the quota. A quota needs a btrfs volume. " +
					"Managed only when set: left out, DSM's value is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{
				Update: true,
				UpdateDescription: "Bounds how long an update waits for DSM to finish applying a copy-on-write, compression or quota change " +
					"in the background. A copy-on-write or compression change on a large shared folder can take longer than the default. " +
					"Defaults to 10m.",
			}),
		},
	}
}

func (r *shareResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "Shared folder name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *shareResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *shareResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config shareResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Description; kit.Known(v) && utf8.RuneCountInString(v.ValueString()) > dsmshare.MaxDescription {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Description too long",
			fmt.Sprintf("DSM refuses a shared-folder description over %d characters.", dsmshare.MaxDescription))
	}

	checkCompression(config.Compression, config.CopyOnWrite, &resp.Diagnostics)

	if v := config.QuotaMB; kit.Known(v) && v.ValueInt64() < 0 {
		resp.Diagnostics.AddAttributeError(path.Root("quota_mb"), "Invalid quota",
			"Set quota_mb to a size in MB, or to 0 for no quota.")
	}

	if v := config.Volume; kit.Known(v) && !validVolumePath(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("volume"), "Invalid volume path",
			"Set volume to a volume path such as /volume1: absolute, without a trailing slash, \"..\" or backslashes.")
	}
}

func (r *shareResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	switch {
	case req.State.Raw.IsNull() && req.Plan.Raw.IsNull():
	case req.State.Raw.IsNull():
		r.planCreate(ctx, req, resp)
	case req.Plan.Raw.IsNull():
		r.planDestroy(ctx, req, resp)
	default:
		r.planUpdate(ctx, req, resp)
	}
}

func (r *shareResource) planCreate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var config shareResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.checkVolume(ctx, config, shareResourceModel{}, &resp.Diagnostics)
}

func (r *shareResource) planDestroy(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var state shareResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A protected shared folder that is already gone has nothing left to
	// protect.
	if protected(state) && !markers.Missing {
		resp.Diagnostics.AddError("Deletion protection is on", protectionDetail(state.Name.ValueString()))
	}
}

func (r *shareResource) planUpdate(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var plan, state, config shareResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if !plan.Name.IsUnknown() && plan.Name.ValueString() != name {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Renaming a shared folder is not supported",
			fmt.Sprintf("Changing name from %q to %q would delete the shared folder and its data, and create an empty one. "+
				"Rename it in DSM and import it under the new name, or declare a new resource.", name, plan.Name.ValueString()))
	}

	if !plan.Volume.IsUnknown() && plan.Volume.ValueString() != state.Volume.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("volume"), "Moving a shared folder is not supported",
			fmt.Sprintf("Changing volume from %q to %q would delete shared folder %q and its data, and create an empty one. Move it in DSM instead.",
				state.Volume.ValueString(), plan.Volume.ValueString(), name))
	}

	// ValidateConfig checked compression against the copy_on_write the
	// configuration sets; left out, it is the one the shared folder has.
	if config.CopyOnWrite.IsNull() && changedBool(config.Compression, state.Compression) {
		checkCompression(config.Compression, state.CopyOnWrite, &resp.Diagnostics)
	}

	// A setting that needs a btrfs volume, or room on it, is checked against
	// the volume when it changes, or is set where state has none.
	if !markers.Missing && !resp.Diagnostics.HasError() &&
		(changedBool(config.CopyOnWrite, state.CopyOnWrite) || changedBool(config.Compression, state.Compression) || changedInt(config.QuotaMB, state.QuotaMB)) {
		r.checkVolume(ctx, config, state, &resp.Diagnostics)
	}

	if markers.Missing && !resp.Diagnostics.HasError() {
		planMissing(plan, name, resp)
	}
}

// planMissing plans the ways out for a protected shared folder that is missing
// on DSM.
func planMissing(plan shareResourceModel, name string, resp *resource.ModifyPlanResponse) {
	switch {
	case plan.DeletionProtection.IsUnknown():
	case plan.DeletionProtection.ValueBool():
		resp.Diagnostics.AddError("Protected shared folder is missing on DSM",
			fmt.Sprintf("DSM no longer lists shared folder %q, which state records with deletion protection on. Its volume may be degraded "+
				"or unmounted, so the provider does not create an empty one in its place. Once the volume is back, the next plan finds it again. "+
				"If it is gone for good: set deletion_protection = false to create a new, empty shared folder, or remove the resource "+
				"(or use a removed block) to forget it.", name))
	default:
		// The exit that creates a new shared folder: a replacement, whose
		// delete finds nothing to delete.
		resp.RequiresReplace = append(resp.RequiresReplace, path.Root("deletion_protection"))
	}
}

func (r *shareResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan shareResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name, settings := plan.Name.ValueString(), settingsFrom(plan)

	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)

	send, err := sendable(ctx, c, settings)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM volumes", err)
		return
	}

	_, exists, err := dsmshare.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folders before create", err)
		return
	}

	if exists {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Shared folder already exists",
			fmt.Sprintf("DSM already has a shared folder named %q. The provider never adopts an existing shared folder; import it with an import block instead.", name))
		return
	}

	if err := dsmshare.Create(ctx, c, name, send); err != nil {
		// A refusal created nothing of ours; whatever exists under this name
		// now belongs to someone else. A busy answer that kept coming while
		// the folder appeared is reconciled like a lost reply.
		switch {
		case client.ErrorCode(err) == dsmshare.CodeExists:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "Shared folder already exists",
				fmt.Sprintf("A shared folder named %q appeared in DSM while this one was being created. The provider never adopts an existing shared folder; import it with an import block instead.", name))
		case !client.OutcomeUnknown(err) && client.ErrorCode(err) != dsmshare.CodeBusy:
			kit.AddError(&resp.Diagnostics, "Creating DSM shared folder", err)
		default:
			// The outcome is unknown: read instead of sending the create
			// again.
			if s, found, readErr := dsmshare.Find(ctx, c, name); readErr == nil && found {
				setShareState(ctx, &resp.State, resp.Identity, s, plan, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, "shared folder", name, plan.DeletionProtection.ValueBool())
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM shared folder", err)
		}

		return
	}

	// Read back until the shared folder appears with its settings and DSM has
	// finished applying them.
	var created dsmshare.Share
	var appeared bool
	settled, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		s, found, err := dsmshare.Find(ctx, c, name)
		if found {
			created, appeared = s, true
		}

		return found && settings.Settled(s), err
	})
	if err != nil && !appeared {
		kit.CreatedUnread(&resp.Diagnostics, "shared folder", name, err)
		return
	}

	if !appeared {
		resp.Diagnostics.AddError("DSM accepted the create, but the shared folder did not appear",
			fmt.Sprintf("No shared folder named exactly %q appeared. If DSM stored it under a different name, remove it in Control Panel > Shared Folder.", name))
		return
	}

	setShareState(ctx, &resp.State, resp.Identity, created, plan, &resp.Diagnostics)

	switch {
	case settled:
	case settings.Matches(created) && err != nil:
		kit.AddWarning(&resp.Diagnostics, "Reading DSM shared folder after create", err)
	case settings.Matches(created):
		resp.Diagnostics.AddWarning("DSM is still applying the shared folder's settings",
			fmt.Sprintf("Shared folder %q was created as configured, but DSM is still working on it in the background.", name))
	default:
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM shared folder after create", err)
		}

		kit.NotStored(&resp.Diagnostics, "shared folder", "settings", plan.DeletionProtection.ValueBool())
	}
}

func (r *shareResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state shareResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	s, found, err := dsmshare.Find(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found {
		// The framework wants an identity even for a removed resource.
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, shareIdentityModel{Name: state.Name})...)
		}

		// A protected shared folder that was ever seen (it has a UUID) stays
		// in state with the missing marker; absence can be transient. An
		// import of a name DSM does not have has no UUID, and fails.
		if protected(state) && kit.Known(state.UUID) {
			resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{Missing: true})...)
			resp.Diagnostics.AddWarning("Protected shared folder is missing on DSM",
				fmt.Sprintf("DSM no longer lists shared folder %q. It stays in state, and plans fail until it is back or the configuration picks a way out.", state.Name.ValueString()))

			return
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if replaced(state, s) {
		resp.Diagnostics.AddError("Shared folder was replaced outside Terraform", replacedDetail(state, s))
		return
	}

	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)

	// Import leaves deletion_protection null; an imported shared folder is
	// protected.
	if !kit.Known(state.DeletionProtection) {
		state.DeletionProtection = types.BoolValue(true)
	}

	setShareState(ctx, &resp.State, resp.Identity, s, state, &resp.Diagnostics)
}

func (r *shareResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config shareResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name, settings := state.Name.ValueString(), settingsFrom(plan)
	settings.Volume = state.Volume.ValueString()

	// The optional settings are sent only where the configuration sets them:
	// left out, the plan holds the value state had, which DSM may have
	// changed since.
	settings.HideUnreadable, settings.CopyOnWrite = kit.BoolPtr(config.HideUnreadable), kit.BoolPtr(config.CopyOnWrite)
	settings.Compression, settings.QuotaMB = kit.BoolPtr(config.Compression), kit.Int64Ptr(config.QuotaMB)

	current, found, err := dsmshare.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Shared folder is missing on DSM", fmt.Sprintf("DSM no longer lists shared folder %q. Refresh to see what Terraform plans next.", name))
		return
	}

	if replaced(state, current) {
		resp.Diagnostics.AddError("Shared folder was replaced outside Terraform", replacedDetail(state, current))
		return
	}

	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)

	// The settings DSM applies in the background are sent only when they
	// change.
	settings = trimUnchanged(settings, current)

	// Only deletion_protection or the timeouts changed: DSM has nothing to
	// store.
	if settings.Matches(current) {
		setShareState(ctx, &resp.State, resp.Identity, unmanaged(current, plan, config), plan, &resp.Diagnostics)
		return
	}

	budget := readBackBudget
	if settings.CopyOnWrite != nil || settings.Compression != nil || settings.QuotaMB != nil {
		timeout, diags := plan.Timeouts.Update(ctx, taskTimeout)
		resp.Diagnostics.Append(diags...)

		budget = timeout
	}

	var updated dsmshare.Share
	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM shared folder",
		Err:     dsmshare.Set(ctx, c, name, settings),
		Budget:  r.data.Budget(budget),
		Done: func(ctx context.Context) (bool, error) {
			s, found, err := dsmshare.Find(ctx, c, name)
			if found {
				updated = s
			}

			return found && settings.Settled(s), err
		},
		NotStored: "The shared folder's settings read back differently from the configuration, or DSM was still applying them " +
			"when the update timed out.",
	})

	if updated.Name != nil {
		setShareState(ctx, &resp.State, resp.Identity, unmanaged(updated, plan, config), plan, &resp.Diagnostics)
	}
}

func (r *shareResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state shareResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	// The missing marker only lets a delete through while the shared folder
	// is still gone; the listing below decides.
	if protected(state) && !markers.Missing {
		resp.Diagnostics.AddError("Deletion protection is on", protectionDetail(name))
		return
	}

	current, found, err := dsmshare.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder before delete", err)
		return
	}

	if !found {
		return
	}

	if protected(state) {
		resp.Diagnostics.AddError("Protected shared folder is back on DSM",
			fmt.Sprintf("Shared folder %q was missing when this plan was made, but DSM lists it again, so it is not deleted. Plan again.", name))
		return
	}

	// Deleting destroys data, so the binding must be proven, not merely not
	// contradicted.
	if !kit.Known(state.UUID) || replaced(state, current) {
		resp.Diagnostics.AddError("Shared folder was replaced outside Terraform", replacedDetail(state, current))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM shared folder",
		Err:     dsmshare.Delete(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmshare.Find(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmshare.CodeNotFound },
		NotStored:   fmt.Sprintf("Shared folder %q is still listed.", name),
	})
}

func (r *shareResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}
