// Package share holds the shared-folder resources, data sources and actions:
// synology_share, synology_share_permissions, their data sources,
// synology_shares, synology_share_snapshots, and the recycle-bin and
// permission-report actions.
package share

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a shared
// folder write; they are slower than user and group writes.
const readBackBudget = 60 * time.Second

// taskTimeout is the default bound on waiting for DSM to finish applying a
// setting it applies in the background, such as a compression change.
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
		Description: "A shared folder (Control Panel > Shared Folder). Deleting it deletes everything in it, so `deletion_protection` " +
			"defaults to true. Creating refuses a shared folder that already exists (import it instead); renaming and moving to another " +
			"volume are refused. If a protected shared folder disappears from DSM, for example while its volume is degraded, it stays in " +
			"state and plans fail until the configuration picks a way out. `hide_unreadable`, `copy_on_write`, `compression` and " +
			"`quota_mb` are managed only when set: left out, they show what DSM has and are never changed. `copy_on_write`, " +
			"`compression` and `quota_mb` need a btrfs volume: on another file system the plan refuses them, even off. The volume must exist and be writable at plan time. Settings the " +
			"provider does not manage, such as encryption, WORM or snapshots, are left as they are.",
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
				Description: "Volume the shared folder lives on, such as `/volume1`. Changing it is refused: moving a shared folder is not supported.",
				Required:    true,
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
				Description: "While true, Terraform refuses to delete the shared folder and its data. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"uuid": schema.StringAttribute{
				Description:   "UUID DSM assigned. The provider refuses to change or delete a shared folder whose UUID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"hide_unreadable": schema.BoolAttribute{
				Description: "Hide subfolders and files from users who have no permission to read them. Left out, DSM's value is kept " +
					"and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"copy_on_write": schema.BoolAttribute{
				Description: "Enable data checksum for advanced data integrity, with copy-on-write (btrfs volumes only). Set when the " +
					"shared folder is created; DSM creates shared folders with it on when it is left out. Changing it afterwards is " +
					"refused at plan time: DSM changes it only as a background move of the shared folder, which its own dialog does not offer.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"compression": schema.BoolAttribute{
				Description: "Enable file compression (btrfs volumes only; needs `copy_on_write`). It can be switched on and off in place; " +
					"DSM applies the change as a background task, which the apply waits for within its timeout. Left out, DSM's value " +
					"is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"quota_mb": schema.Int64Attribute{
				Description: "Shared-folder quota in MB (1 GB = 1024 MB); 0 removes the quota (btrfs volumes only). It must be below the " +
					"volume's size. Left out, DSM's value is kept and shown.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{
				Update: true,
				UpdateDescription: "Bounds how long an update waits for DSM to finish applying a compression or quota change in the " +
					"background. Defaults to 10m.",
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

	if v := config.Description; !v.IsNull() && !v.IsUnknown() && utf8.RuneCountInString(v.ValueString()) > dsmshare.MaxDescription {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Description too long",
			fmt.Sprintf("DSM refuses a shared-folder description over %d characters.", dsmshare.MaxDescription))
	}

	if config.Compression.ValueBool() && known(config.CopyOnWrite) && !config.CopyOnWrite.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("compression"), "Compression needs copy-on-write",
			"DSM compresses only shared folders with copy_on_write on; it refuses compression = true with copy_on_write = false.")
	}

	if v := config.QuotaMB; known(v) && v.ValueInt64() < 0 {
		resp.Diagnostics.AddAttributeError(path.Root("quota_mb"), "Invalid quota",
			"Set quota_mb to a size in MB, or to 0 for no quota.")
	}

	if v := config.Volume; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		if !strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.Contains(s, "..") || strings.Contains(s, `\`) {
			resp.Diagnostics.AddAttributeError(path.Root("volume"), "Invalid volume path",
				"Set volume to a volume path such as /volume1: absolute, without a trailing slash, \"..\" or backslashes.")
		}
	}
}

func (r *shareResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		if req.Plan.Raw.IsNull() {
			return
		}

		var plan, config shareResourceModel
		resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
		if resp.Diagnostics.HasError() {
			return
		}

		if checkCompression(plan, "", &resp.Diagnostics); resp.Diagnostics.HasError() {
			return
		}

		r.checkVolume(ctx, plan, config, &resp.Diagnostics)

		return
	}

	var state shareResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	markers, diags := kit.ReadMarkers(ctx, req.Private)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.Plan.Raw.IsNull() {
		// A protected shared folder that is already gone has nothing left
		// to protect.
		if protected(state) && !markers.Missing {
			resp.Diagnostics.AddError("Deletion protection is on", protectionDetail(state.Name.ValueString()))
		}

		return
	}

	var plan, config shareResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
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

	if known(plan.CopyOnWrite) && known(state.CopyOnWrite) && plan.CopyOnWrite.ValueBool() != state.CopyOnWrite.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("copy_on_write"), "Changing copy-on-write is not supported",
			fmt.Sprintf("Shared folder %q has copy_on_write = %t. DSM changes it only as a background move of the shared folder, which "+
				"its own dialog does not offer, so the provider does not either. Set copy_on_write back to %t, or leave it out.",
				name, state.CopyOnWrite.ValueBool(), state.CopyOnWrite.ValueBool()))
	}

	if changedBool(plan.Compression, state.Compression) {
		checkCompression(plan, name, &resp.Diagnostics)
	}

	// A setting that needs a btrfs volume, or room on it, is checked against
	// the volume when it changes, or is set where state has none.
	if !markers.Missing && !resp.Diagnostics.HasError() &&
		(changedBool(plan.Compression, state.Compression) || changedInt(plan.QuotaMB, state.QuotaMB) || changedBool(plan.CopyOnWrite, state.CopyOnWrite)) {
		r.checkVolume(ctx, plan, config, &resp.Diagnostics)
	}

	if resp.Diagnostics.HasError() || !markers.Missing {
		return
	}

	// The shared folder is protected and missing on DSM.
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
	var plan, config shareResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name, settings := plan.Name.ValueString(), settingsFrom(plan)

	resp.Diagnostics.Append(kit.WriteMarkers(ctx, resp.Private, kit.Markers{})...)

	// The plan checked the volume; it may have changed since.
	if r.checkVolume(ctx, plan, config, &resp.Diagnostics); resp.Diagnostics.HasError() {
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

	if err := dsmshare.Create(ctx, c, name, settings); err != nil {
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

	if !settled {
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
		if protected(state) && !state.UUID.IsNull() && !state.UUID.IsUnknown() {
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
	if state.DeletionProtection.IsNull() || state.DeletionProtection.IsUnknown() {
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
	settings.HideUnreadable, settings.Compression, settings.QuotaMB = boolPtr(config.HideUnreadable), boolPtr(config.Compression), intPtr(config.QuotaMB)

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
	// change; copy-on-write never is (the plan refuses a change).
	settings = trimUnchanged(settings, current)

	// Only deletion_protection or the timeouts changed: DSM has nothing to
	// store.
	if settings.Matches(current) {
		setShareState(ctx, &resp.State, resp.Identity, unmanaged(current, plan, config), plan, &resp.Diagnostics)
		return
	}

	budget := readBackBudget
	if settings.Compression != nil || settings.QuotaMB != nil {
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

// unmanaged returns s with the optional settings the configuration leaves out
// as the plan holds them. The update did not write them, and the plan took
// them from state, so state stays as planned; a change DSM made since shows
// at the next refresh.
func unmanaged(s dsmshare.Share, plan, config shareResourceModel) dsmshare.Share {
	for _, b := range []struct {
		config, plan types.Bool
		target       **bool
	}{
		{config.HideUnreadable, plan.HideUnreadable, &s.HideUnreadable},
		{config.CopyOnWrite, plan.CopyOnWrite, &s.CopyOnWrite},
		{config.Compression, plan.Compression, &s.Compression},
	} {
		if b.config.IsNull() && !b.plan.IsUnknown() {
			*b.target = b.plan.ValueBoolPointer()
		}
	}

	if config.QuotaMB.IsNull() && !plan.QuotaMB.IsUnknown() {
		s.QuotaMB = plan.QuotaMB.ValueInt64Pointer()
	}

	return s
}

// checkCompression refuses compression on a shared folder whose copy-on-write
// is off, which DSM refuses with a generic error. name is the shared folder
// state holds, or "" on create.
func checkCompression(plan shareResourceModel, name string, diags *diag.Diagnostics) {
	if !known(plan.Compression) || !plan.Compression.ValueBool() || !known(plan.CopyOnWrite) || plan.CopyOnWrite.ValueBool() {
		return
	}

	detail := "DSM compresses only shared folders with copy_on_write on; it refuses compression = true with copy_on_write = false."
	if name != "" {
		detail = fmt.Sprintf("Shared folder %q has copy_on_write = false, which cannot be changed, and DSM compresses only shared folders "+
			"with copy-on-write on. Leave compression out, or set it to false.", name)
	}

	diags.AddAttributeError(path.Root("compression"), "Compression needs copy-on-write", detail)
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
	if state.UUID.IsNull() || state.UUID.IsUnknown() || replaced(state, current) {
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

// protected treats a null deletion_protection as true.
func protected(state shareResourceModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

func protectionDetail(name string) string {
	return kit.ProtectionDetail("shared folder", name) + " Deleting a shared folder deletes everything in it."
}

// settingsFrom takes the settings from a plan. The optional ones are set
// only when the plan knows them: left out of the configuration on create,
// they are unknown and DSM's defaults apply.
func settingsFrom(m shareResourceModel) dsmshare.Settings {
	return dsmshare.Settings{
		Volume:              m.Volume.ValueString(),
		Description:         m.Description.ValueString(),
		Hidden:              m.Hidden.ValueBool(),
		RecycleBin:          m.RecycleBin.ValueBool(),
		RecycleBinAdminOnly: m.RecycleBinAdminOnly.ValueBool(),
		HideUnreadable:      boolPtr(m.HideUnreadable),
		CopyOnWrite:         boolPtr(m.CopyOnWrite),
		Compression:         boolPtr(m.Compression),
		QuotaMB:             intPtr(m.QuotaMB),
	}
}

// trimUnchanged leaves out of an update the optional settings DSM already
// shows, and copy-on-write, which an update never sends.
func trimUnchanged(s dsmshare.Settings, current dsmshare.Share) dsmshare.Settings {
	s.CopyOnWrite = nil

	if s.HideUnreadable != nil && current.HideUnreadable != nil && *s.HideUnreadable == *current.HideUnreadable {
		s.HideUnreadable = nil
	}

	if s.Compression != nil && current.Compression != nil && *s.Compression == *current.Compression {
		s.Compression = nil
	}

	if s.QuotaMB != nil && current.QuotaMB != nil && *s.QuotaMB == *current.QuotaMB {
		s.QuotaMB = nil
	}

	return s
}

func boolPtr(v types.Bool) *bool {
	if !known(v) {
		return nil
	}

	b := v.ValueBool()

	return &b
}

func intPtr(v types.Int64) *int64 {
	if !known(v) {
		return nil
	}

	n := v.ValueInt64()

	return &n
}

// known reports a value that is neither null nor unknown.
func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func changedBool(plan, state types.Bool) bool {
	return known(plan) && (!known(state) || plan.ValueBool() != state.ValueBool())
}

func changedInt(plan, state types.Int64) bool {
	return known(plan) && (!known(state) || plan.ValueInt64() != state.ValueInt64())
}

// checkVolume checks, before anything is written, that the planned volume
// exists and is writable, and that the settings planned for it fit it: the
// btrfs-only settings need btrfs, compression an ordinary (not peta) volume,
// and a quota a volume with quota support and room for it. On another file
// system the btrfs-only settings are refused whenever the configuration sets
// them, even off: DSM may not report them there, so a read-back could never
// show them. It reads SYNO.Core.Storage.Volume list, never get, whose answer
// for a missing volume is a transient code.
func (r *shareResource) checkVolume(ctx context.Context, plan, config shareResourceModel, diags *diag.Diagnostics) {
	if r.data == nil || r.data.Client == nil || !known(plan.Volume) {
		return
	}

	volume := plan.Volume.ValueString()

	v, found, err := dsmshare.FindVolume(ctx, r.data.Client, volume)
	if err != nil {
		kit.AddError(diags, "Reading DSM volumes", err)
		return
	}

	if !found {
		diags.AddAttributeError(path.Root("volume"), "Volume not found",
			fmt.Sprintf("DSM has no volume %q (Storage Manager lists the volumes it has), so no shared folder can live there.", volume))
		return
	}

	if why := v.Problem(); why != "" {
		diags.AddAttributeError(path.Root("volume"), "Volume cannot take shared-folder changes",
			fmt.Sprintf("Volume %q %s, so DSM cannot create or change a shared folder on it. Repair it in Storage Manager first.", volume, why))
		return
	}

	quota := intPtr(plan.QuotaMB)

	if !v.Btrfs() {
		for _, a := range []struct {
			name string
			set  bool
		}{
			// An unknown value is checked once it is known: by the plan
			// Terraform makes again at apply, and by Create.
			{"copy_on_write", known(config.CopyOnWrite)},
			{"compression", known(config.Compression)},
			{"quota_mb", known(config.QuotaMB)},
		} {
			if a.set {
				diags.AddAttributeError(path.Root(a.name), "Setting needs a btrfs volume",
					fmt.Sprintf("Volume %q is not btrfs, and DSM offers %s on btrfs volumes only. Leave it out of the configuration.", volume, a.name))
			}
		}

		return
	}

	if plan.Compression.ValueBool() && (v.Attribute == nil || *v.Attribute != "generic") {
		diags.AddAttributeError(path.Root("compression"), "Compression is not available on this volume",
			fmt.Sprintf("DSM offers compression only on ordinary btrfs volumes, and volume %q is not one.", volume))
	}

	if quota == nil || *quota == 0 {
		return
	}

	if v.QuotaStatus != nil && *v.QuotaStatus == "incompatible" {
		diags.AddAttributeError(path.Root("quota_mb"), "Quota is not available on this volume",
			fmt.Sprintf("DSM reports shared-folder quotas as incompatible on volume %q.", volume))
	} else if total := v.TotalMB(); total >= 0 && *quota >= total {
		diags.AddAttributeError(path.Root("quota_mb"), "Quota too large",
			fmt.Sprintf("quota_mb = %d is not below the size of volume %q (%d MB); DSM refuses it.", *quota, volume, total))
	}
}

// replaced reports whether DSM's shared folder carries a different UUID from
// the one in state: same name, different folder.
func replaced(state shareResourceModel, s dsmshare.Share) bool {
	return !state.UUID.IsNull() && !state.UUID.IsUnknown() && *s.UUID != state.UUID.ValueString()
}

func replacedDetail(state shareResourceModel, s dsmshare.Share) string {
	return kit.ReplacedDetail("shared folder", state.Name.ValueString(), "UUID", *s.UUID, state.UUID.ValueString())
}

// setShareState writes the observed shared folder to state and identity, with
// the protection Terraform tracks itself. dsmshare.Find only returns a shared
// folder with its name and UUID.
// The protection and the timeouts come from base, a plan or the prior state.
func setShareState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, s dsmshare.Share, base shareResourceModel, diags *diag.Diagnostics) {
	str := func(p *string) types.String {
		if p == nil {
			return types.StringValue("")
		}

		return types.StringValue(*p)
	}

	diags.Append(state.Set(ctx, shareResourceModel{
		ID:                  types.StringValue(*s.Name),
		Name:                types.StringValue(*s.Name),
		Volume:              types.StringPointerValue(s.Volume),
		Description:         str(s.Description),
		Hidden:              types.BoolPointerValue(s.Hidden),
		RecycleBin:          types.BoolPointerValue(s.RecycleBin),
		RecycleBinAdminOnly: types.BoolPointerValue(s.RecycleBinAdminOnly),
		DeletionProtection:  base.DeletionProtection,
		UUID:                types.StringValue(*s.UUID),
		HideUnreadable:      types.BoolPointerValue(s.HideUnreadable),
		CopyOnWrite:         types.BoolPointerValue(s.CopyOnWrite),
		Compression:         types.BoolPointerValue(s.Compression),
		QuotaMB:             types.Int64PointerValue(s.QuotaMB),
		Timeouts:            base.Timeouts,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, shareIdentityModel{Name: types.StringValue(*s.Name)})...)
	}
}
