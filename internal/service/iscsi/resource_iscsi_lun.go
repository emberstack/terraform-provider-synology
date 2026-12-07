package iscsi

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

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
	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const lunKind = "iSCSI LUN"

var (
	_ resource.ResourceWithConfigure      = (*iscsiLUNResource)(nil)
	_ resource.ResourceWithImportState    = (*iscsiLUNResource)(nil)
	_ resource.ResourceWithIdentity       = (*iscsiLUNResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*iscsiLUNResource)(nil)
	_ resource.ResourceWithValidateConfig = (*iscsiLUNResource)(nil)
)

// NewISCSILUNResource returns the synology_iscsi_lun resource.
func NewISCSILUNResource() resource.Resource {
	return &iscsiLUNResource{}
}

type iscsiLUNResource struct {
	data *kit.ProviderData
}

type iscsiLUNResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Location           types.String `tfsdk:"location"`
	SizeBytes          types.Int64  `tfsdk:"size_bytes"`
	Description        types.String `tfsdk:"description"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
	UUID               types.String `tfsdk:"uuid"`
	Type               types.String `tfsdk:"type"`
}

type nameIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *iscsiLUNResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_iscsi_lun"
}

func (r *iscsiLUNResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An iSCSI LUN (SAN Manager > LUN). The provider creates thin-provisioned LUNs on Btrfs volumes, the kind DSM's " +
			"wizard makes there by default; an imported LUN of another kind can be managed too. A LUN holds an initiator's data, so " +
			"`deletion_protection` defaults to true, and a LUN a target still presents is never deleted, although DSM itself would " +
			"delete it: unmap it first. Creating refuses a LUN name that exists (import it instead); renaming, moving to another " +
			"volume and shrinking are refused. Present it to initiators with `synology_iscsi_target`'s `lun_uuids`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The LUN name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "LUN name, unique on DSM. Changing it is refused: replacing a LUN would delete its data.",
				Required:    true,
			},
			"location": schema.StringAttribute{
				Description: "Btrfs volume the LUN lives on, such as `/volume1`. Changing it is refused: moving a LUN is not supported.",
				Required:    true,
			},
			"size_bytes": schema.Int64Attribute{
				Description: "Size in bytes: a whole number of GiB (1073741824), at least 1 GiB. A thin LUN takes space only as data is " +
					"written. It can grow; shrinking is refused, because DSM cannot shrink a LUN.",
				Required: true,
			},
			"description": schema.StringAttribute{
				Description: "Description, up to 128 characters. Defaults to empty.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the LUN and its data. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"uuid": schema.StringAttribute{
				Description: "UUID DSM assigned; targets present the LUN by it. The provider refuses to change or delete a LUN whose " +
					"UUID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"type": schema.StringAttribute{
				Description: "DSM's LUN type: `BLUN` for the thin Btrfs LUN the provider creates; an imported LUN of another kind " +
					"reads its own, such as `BLUN_THICK`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *iscsiLUNResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{Description: "LUN name.", RequiredForImport: true},
		},
	}
}

func (r *iscsiLUNResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *iscsiLUNResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config iscsiLUNResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.SizeBytes; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < dsmiscsi.GiB || v.ValueInt64()%dsmiscsi.GiB != 0) {
		resp.Diagnostics.AddAttributeError(path.Root("size_bytes"), "Invalid LUN size",
			fmt.Sprintf("size_bytes must be a whole number of GiB (%d bytes), at least 1 GiB; got %d.", dsmiscsi.GiB, v.ValueInt64()))
	}

	if v := config.Description; !v.IsNull() && !v.IsUnknown() && utf8.RuneCountInString(v.ValueString()) > maxLUNDescription {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Description too long",
			fmt.Sprintf("A LUN description takes at most %d characters.", maxLUNDescription))
	}

	if v := config.Location; !v.IsNull() && !v.IsUnknown() {
		s := v.ValueString()
		if !strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.Contains(s, "..") || strings.Contains(s, `\`) {
			resp.Diagnostics.AddAttributeError(path.Root("location"), "Invalid volume path",
				"Set location to a volume path such as /volume1: absolute, without a trailing slash, \"..\" or backslashes.")
		}
	}

	if v := config.Name; !v.IsNull() && !v.IsUnknown() && strings.TrimSpace(v.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Empty LUN name", "Set name to a non-empty LUN name.")
	}
}

// maxLUNDescription is the longest description DSM's iSCSI Manager takes.
const maxLUNDescription = 128

func (r *iscsiLUNResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state iscsiLUNResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.Plan.Raw.IsNull() {
		if lunProtected(state) {
			resp.Diagnostics.AddError("Deletion protection is on", lunProtectionDetail(state.Name.ValueString()))
		}

		return
	}

	var plan iscsiLUNResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if !plan.Name.IsUnknown() && plan.Name.ValueString() != name {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Renaming an iSCSI LUN is not supported",
			fmt.Sprintf("Changing name from %q to %q would delete the LUN and its data, and create an empty one. "+
				"Rename it in SAN Manager and import it under the new name, or declare a new resource.", name, plan.Name.ValueString()))
	}

	if !plan.Location.IsUnknown() && plan.Location.ValueString() != state.Location.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("location"), "Moving an iSCSI LUN is not supported",
			fmt.Sprintf("Changing location from %q to %q would delete LUN %q and its data, and create an empty one.",
				state.Location.ValueString(), plan.Location.ValueString(), name))
	}

	if !plan.SizeBytes.IsUnknown() && !state.SizeBytes.IsNull() && plan.SizeBytes.ValueInt64() < state.SizeBytes.ValueInt64() {
		resp.Diagnostics.AddAttributeError(path.Root("size_bytes"), "Shrinking an iSCSI LUN is not supported",
			fmt.Sprintf("LUN %q has %d bytes; DSM only grows a LUN, so size_bytes cannot go down to %d.", name, state.SizeBytes.ValueInt64(), plan.SizeBytes.ValueInt64()))
	}
}

func (r *iscsiLUNResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan iscsiLUNResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name, location := plan.Name.ValueString(), plan.Location.ValueString()

	existing, exists, err := dsmiscsi.FindLUN(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI LUNs before create", err)
		return
	}

	if exists {
		detail := fmt.Sprintf("DSM already has an iSCSI LUN named %q. The provider never adopts an existing LUN; import it with an import block instead.", name)
		if existing.Deleting() {
			detail = fmt.Sprintf("DSM is still deleting an iSCSI LUN named %q. Apply again once SAN Manager no longer lists it.", name)
		}

		resp.Diagnostics.AddAttributeError(path.Root("name"), "iSCSI LUN already exists", detail)

		return
	}

	volume, found, err := dsmstorage.FindVolume(ctx, c, location)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM volumes before create", err)
		return
	}

	if !found || volume.FSType == nil || *volume.FSType != "btrfs" {
		resp.Diagnostics.AddAttributeError(path.Root("location"), "Not a Btrfs volume",
			fmt.Sprintf("DSM lists no Btrfs volume at %q. The provider creates thin LUNs on Btrfs volumes only; see synology_storage_volumes.", location))

		return
	}

	uuid, err := dsmiscsi.CreateLUN(ctx, c, name, plan.Description.ValueString(), location, plan.SizeBytes.ValueInt64())
	if err != nil {
		switch {
		case client.ErrorCode(err) == dsmiscsi.CodeLUNNameTaken:
			resp.Diagnostics.AddAttributeError(path.Root("name"), "iSCSI LUN already exists",
				fmt.Sprintf("An iSCSI LUN named %q appeared in DSM while this one was being created. The provider never adopts an existing LUN; import it instead.", name))
		case !client.OutcomeUnknown(err):
			kit.AddError(&resp.Diagnostics, "Creating DSM iSCSI LUN", err)
		default:
			if l, found, readErr := dsmiscsi.FindLUN(ctx, c, name); readErr == nil && found && !l.Deleting() {
				setLUNState(ctx, &resp.State, resp.Identity, l, plan.DeletionProtection, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, lunKind, name, plan.DeletionProtection.ValueBool())
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM iSCSI LUN", err)
		}

		return
	}

	var created dsmiscsi.LUN

	ready, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		l, found, err := dsmiscsi.FindLUN(ctx, c, name)
		created = l

		return found && !l.Busy(), err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, lunKind, name, err)
		return
	}

	switch {
	case created.Name == "":
		resp.Diagnostics.AddError("DSM accepted the create, but the iSCSI LUN did not appear",
			fmt.Sprintf("No iSCSI LUN named exactly %q appeared. If DSM stored it under another name, delete it in SAN Manager.", name))

		return
	case created.UUID != uuid:
		resp.Diagnostics.AddError("DSM lists another iSCSI LUN under the name",
			fmt.Sprintf("DSM answered the create of %q with UUID %s, but lists UUID %s under the name. Nothing is saved; check SAN Manager.", name, uuid, created.UUID))

		return
	}

	setLUNState(ctx, &resp.State, resp.Identity, created, plan.DeletionProtection, &resp.Diagnostics)

	switch {
	case !ready:
		resp.Diagnostics.AddWarning("DSM is still preparing the iSCSI LUN",
			fmt.Sprintf("SAN Manager lists LUN %q, but not yet as ready (status %q). It is saved; check it in SAN Manager.", name, deref(created.Status)))
	case !lunMatches(created, plan.Description.ValueString(), plan.SizeBytes.ValueInt64()):
		kit.NotStored(&resp.Diagnostics, lunKind, "size or description", plan.DeletionProtection.ValueBool())
	}
}

func (r *iscsiLUNResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state iscsiLUNResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	l, found, err := dsmiscsi.FindLUN(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI LUN", err)
		return
	}

	// A LUN DSM is deleting is gone for every purpose.
	if !found || l.Deleting() {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, nameIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if lunReplaced(state, l) {
		resp.Diagnostics.AddError("iSCSI LUN was replaced outside Terraform", lunReplacedDetail(state, l))
		return
	}

	// Import leaves deletion_protection null; an imported LUN is protected.
	protection := state.DeletionProtection
	if protection.IsNull() || protection.IsUnknown() {
		protection = types.BoolValue(true)
	}

	setLUNState(ctx, &resp.State, resp.Identity, l, protection, &resp.Diagnostics)
}

func (r *iscsiLUNResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state iscsiLUNResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name := state.Name.ValueString()

	current, found, err := dsmiscsi.FindLUN(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI LUN before update", err)
		return
	}

	if !found || current.Deleting() {
		resp.Diagnostics.AddError("iSCSI LUN is missing on DSM", fmt.Sprintf("DSM no longer lists iSCSI LUN %q. Refresh to see what Terraform plans next.", name))
		return
	}

	if lunReplaced(state, current) {
		resp.Diagnostics.AddError("iSCSI LUN was replaced outside Terraform", lunReplacedDetail(state, current))
		return
	}

	description, size := plan.Description.ValueString(), plan.SizeBytes.ValueInt64()

	if lunMatches(current, description, size) {
		setLUNState(ctx, &resp.State, resp.Identity, current, plan.DeletionProtection, &resp.Diagnostics)
		return
	}

	var grow int64
	if current.Size == nil || *current.Size != size {
		grow = size
	}

	var updated dsmiscsi.LUN
	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM iSCSI LUN",
		Err:     dsmiscsi.SetLUN(ctx, c, current.UUID, description, grow),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			l, found, err := dsmiscsi.FindLUN(ctx, c, name)
			if found {
				updated = l
			}

			return found && lunMatches(l, description, size) && !l.Busy(), err
		},
		NotStored: "The LUN's size or description reads back differently from the configuration.",
	})

	if updated.Name != "" {
		setLUNState(ctx, &resp.State, resp.Identity, updated, plan.DeletionProtection, &resp.Diagnostics)
	}
}

func (r *iscsiLUNResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state iscsiLUNResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	if lunProtected(state) {
		resp.Diagnostics.AddError("Deletion protection is on", lunProtectionDetail(name))
		return
	}

	current, found, err := dsmiscsi.FindLUN(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM iSCSI LUN before delete", err)
		return
	}

	gone := func(ctx context.Context) (bool, error) {
		_, found, err := dsmiscsi.FindLUN(ctx, c, name)
		return !found, err
	}

	if !found {
		return
	}

	// Deleting a LUN destroys data, so the binding must be proven.
	if state.UUID.IsNull() || state.UUID.IsUnknown() || lunReplaced(state, current) {
		resp.Diagnostics.AddError("iSCSI LUN was replaced outside Terraform", lunReplacedDetail(state, current))
		return
	}

	if !current.Deleting() {
		if current.IsMapped() {
			resp.Diagnostics.AddError("iSCSI LUN is still presented by a target",
				fmt.Sprintf("A target still presents LUN %q, so an initiator may be using it; DSM would delete it anyway. Remove its UUID "+
					"from the target's lun_uuids (synology_iscsi_target), or unmap it in SAN Manager, then apply again.", name))

			return
		}

		kit.Settle(ctx, &resp.Diagnostics, kit.Write{
			Summary:     "Deleting DSM iSCSI LUN",
			Err:         dsmiscsi.DeleteLUN(ctx, c, current.UUID),
			Budget:      r.data.Budget(deleteBudget),
			Done:        gone,
			AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmiscsi.CodeLUNNotFound },
			NotStored:   fmt.Sprintf("iSCSI LUN %q is still listed; DSM may still be deleting it.", name),
		})

		return
	}

	// Someone else's delete is running: wait for it.
	if done, err := kit.Converge(ctx, r.data.Budget(deleteBudget), gone); err != nil || !done {
		kit.AddError(&resp.Diagnostics, "Waiting for DSM to delete the iSCSI LUN",
			kit.Problemf("DSM is deleting iSCSI LUN %q, but still lists it", name))
	}
}

func (r *iscsiLUNResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

func lunProtected(state iscsiLUNResourceModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

func lunProtectionDetail(name string) string {
	return kit.ProtectionDetail(lunKind, name) + " Deleting a LUN deletes the data initiators stored on it."
}

func lunReplaced(state iscsiLUNResourceModel, l dsmiscsi.LUN) bool {
	return !state.UUID.IsNull() && !state.UUID.IsUnknown() && l.UUID != state.UUID.ValueString()
}

func lunReplacedDetail(state iscsiLUNResourceModel, l dsmiscsi.LUN) string {
	return kit.ReplacedDetail(lunKind, state.Name.ValueString(), "UUID", l.UUID, state.UUID.ValueString())
}

// lunMatches reports whether DSM's LUN has the configured description and
// size.
func lunMatches(l dsmiscsi.LUN, description string, size int64) bool {
	return deref(l.Description) == description && l.Size != nil && *l.Size == size
}

func deref(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// setLUNState writes the observed LUN to state and identity, with the
// protection Terraform tracks itself.
func setLUNState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, l dsmiscsi.LUN, protection types.Bool, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, iscsiLUNResourceModel{
		ID:                 types.StringValue(l.Name),
		Name:               types.StringValue(l.Name),
		Location:           types.StringPointerValue(l.Location),
		SizeBytes:          types.Int64PointerValue(l.Size),
		Description:        types.StringValue(deref(l.Description)),
		DeletionProtection: protection,
		UUID:               types.StringValue(l.UUID),
		Type:               types.StringPointerValue(l.Type),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, nameIdentityModel{Name: types.StringValue(l.Name)})...)
	}
}
