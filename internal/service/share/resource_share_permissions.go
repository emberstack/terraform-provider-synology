package share

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*sharePermissionsResource)(nil)
	_ resource.ResourceWithImportState    = (*sharePermissionsResource)(nil)
	_ resource.ResourceWithIdentity       = (*sharePermissionsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*sharePermissionsResource)(nil)
)

// NewSharePermissionsResource returns the synology_share_permissions resource.
func NewSharePermissionsResource() resource.Resource {
	return &sharePermissionsResource{}
}

type sharePermissionsResource struct {
	data *kit.ProviderData
}

type sharePermissionsResourceModel struct {
	ID        types.String `tfsdk:"id"`
	Share     types.String `tfsdk:"share"`
	ShareUUID types.String `tfsdk:"share_uuid"`
	Users     types.Map    `tfsdk:"users"`
	Groups    types.Map    `tfsdk:"groups"`
}

type sharePermissionsIdentityModel struct {
	Share types.String `tfsdk:"share"`
}

func (r *sharePermissionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_permissions"
}

func (r *sharePermissionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The complete set of explicit local-user and local-group permissions on one shared folder (Control Panel > " +
			"Shared Folder > Edit > Permissions). It is authoritative: an explicit permission on the folder that the configuration does " +
			"not list is removed. Changes that lower access are applied before changes that raise it. Creating refuses to remove or " +
			"lower permissions the folder already has, because a plan cannot show them: import the policy to review them as a diff. " +
			"A principal with a custom (advanced) permission makes the provider refuse to manage the folder. While the shared folder " +
			"is unavailable, the policy stays in state unchanged; when the shared folder is recreated, the policy leaves state with a " +
			"warning and the next apply creates it on the new folder. Permission writes on one folder are serialised across the " +
			"Terraform runs of one user on one machine that name DSM by the same endpoint; for other runs, an update that finds " +
			"DSM's permissions changed since the plan stops, which catches most concurrent changes but not one that lands between " +
			"that check and the write. Destroying forgets the policy and leaves DSM as it is.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The shared folder name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"share": schema.StringAttribute{
				Description:   "Shared folder name. Changing it forgets the policy on the old folder and applies it to the new one.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"share_uuid": schema.StringAttribute{
				Description:   "UUID of the shared folder. The provider refuses to manage a folder whose UUID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"users": schema.MapAttribute{
				Description: "Local users with an explicit permission, by name: `read_only`, `read_write` or `deny`. Any other user has " +
					"none and gets what its groups grant. Defaults to empty.",
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, map[string]attr.Value{})),
			},
			"groups": schema.MapAttribute{
				Description: "Local groups with an explicit permission, by name: `read_only`, `read_write` or `deny`. Must name " +
					"`administrators`, normally with `read_write`; leaving it out would remove its access.",
				ElementType: types.StringType,
				Required:    true,
			},
		},
	}
}

func (r *sharePermissionsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"share": identityschema.StringAttribute{
				Description:       "Shared folder name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *sharePermissionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *sharePermissionsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config sharePermissionsResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, a := range []struct {
		attr string
		m    types.Map
	}{{"users", config.Users}, {"groups", config.Groups}} {
		attr, m := a.attr, a.m
		if m.IsNull() || m.IsUnknown() {
			continue
		}

		elements := m.Elements()
		for _, name := range slices.Sorted(maps.Keys(elements)) {
			v := elements[name]
			s, ok := v.(types.String)
			if !ok || s.IsUnknown() {
				continue
			}

			if strings.TrimSpace(name) == "" || s.IsNull() || !dsmshare.ValidAccess(s.ValueString()) {
				resp.Diagnostics.AddAttributeError(path.Root(attr), "Invalid permission",
					fmt.Sprintf("Each entry needs a principal name and one of read_only, read_write or deny; %q has %s. Leave a principal out to give it no explicit permission.", name, s.String()))
			}
		}
	}

	if config.Groups.IsNull() || config.Groups.IsUnknown() {
		return
	}

	raw, ok := config.Groups.Elements()["administrators"]
	admins, _ := raw.(types.String)

	switch {
	case !ok:
		resp.Diagnostics.AddAttributeError(path.Root("groups"), "administrators is missing",
			"The policy is authoritative, so leaving administrators out would remove its access to this shared folder. "+
				`Add administrators = "read_write", or set another level on purpose.`)
	case admins.IsUnknown():
	case admins.ValueString() != dsmshare.AccessReadWrite:
		resp.Diagnostics.AddAttributeWarning(path.Root("groups"), "administrators does not have read_write",
			"Administrators will have less than full access to this shared folder, as configured.")
	}
}

func (r *sharePermissionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan sharePermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)

	desired, diags := desiredPolicy(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	share := plan.Share.ValueString()

	unlock, err := dsmshare.LockPermissionsAcross(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Locking the shared folder's permissions", err)
		return
	}
	defer unlock()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folders", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("share"), "No such shared folder", fmt.Sprintf("DSM has no shared folder named %q.", share))
		return
	}

	current, ok := readPermissions(ctx, c, share, &resp.Diagnostics)
	if !ok {
		return
	}

	if !principalsExist(current, desired, &resp.Diagnostics) {
		return
	}

	// A plan for a new resource shows only what it grants. Removing or
	// lowering a permission the folder already has would be invisible, so
	// it is refused.
	var hidden []string
	for _, t := range []dsmshare.PrincipalType{dsmshare.LocalUser, dsmshare.LocalGroup} {
		existing := current.Explicit(t)
		for _, name := range existing.Names() {
			have, want := existing[name], desired[t][name]
			if want == dsmshare.AccessNone || dsmshare.AccessRank(want) < dsmshare.AccessRank(have) {
				hidden = append(hidden, fmt.Sprintf("%s %s: %s -> %s", t, name, have, orNone(want)))
			}
		}
	}

	if len(hidden) > 0 {
		resp.Diagnostics.AddError("Shared folder already has permissions this would remove or lower",
			fmt.Sprintf("Applying this policy to %q would change: %s. A plan for a new resource cannot show those changes, so the provider does not make them. "+
				"Import the policy with an import block to review them as a diff, or add them to the configuration.", share, strings.Join(hidden, "; ")))
		return
	}

	observed, applyErr := apply(ctx, c, share, current, desired, r.data.Budget(readBackBudget))
	if observed != nil {
		setPermissionsState(ctx, &resp.State, resp.Identity, share, *sh.UUID, *observed, &resp.Diagnostics)
	}

	reportApply(&resp.Diagnostics, observed, desired, applyErr)
}

func (r *sharePermissionsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state sharePermissionsResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	share := state.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	seen := !state.ShareUUID.IsNull() && !state.ShareUUID.IsUnknown()

	if !found {
		// A policy seen before stays while its shared folder is missing,
		// which may be a degraded or unmounted volume. An import of a name
		// DSM does not have was never seen, and fails.
		if seen {
			resp.Diagnostics.AddWarning("Shared folder is unavailable",
				fmt.Sprintf("DSM does not list shared folder %q, so its permissions cannot be read. They stay in state unchanged; once the "+
					"shared folder is back, the next plan reads them again. If it is gone for good, remove this resource from Terraform.", share))

			return
		}

		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, sharePermissionsIdentityModel{Share: state.Share})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	// The shared folder was recreated, by Terraform or in DSM: the policy in
	// state belonged to the old one. It leaves state, and the next plan
	// creates it on the new folder, where creating refuses to remove or lower
	// permissions the folder already has.
	if seen && *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("Shared folder %q has a new UUID, so the permissions in state belonged to the folder it replaced. Terraform plans to apply them to the new folder.", share))

		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, sharePermissionsIdentityModel{Share: state.Share})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	snap, ok := readPermissions(ctx, c, share, &resp.Diagnostics)
	if !ok {
		return
	}

	setPermissionsState(ctx, &resp.State, resp.Identity, share, *sh.UUID, snap, &resp.Diagnostics)
}

func (r *sharePermissionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state sharePermissionsResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	desired, diags := desiredPolicy(ctx, plan)
	resp.Diagnostics.Append(diags...)

	prior, diags := desiredPolicy(ctx, state)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	share := state.Share.ValueString()

	unlock, err := dsmshare.LockPermissionsAcross(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Locking the shared folder's permissions", err)
		return
	}
	defer unlock()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found || *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddError("Shared folder is gone or was replaced",
			fmt.Sprintf("DSM no longer lists shared folder %q with the UUID in state. Refresh to see what Terraform plans next.", share))
		return
	}

	current, ok := readPermissions(ctx, c, share, &resp.Diagnostics)
	if !ok {
		return
	}

	// The plan was made against prior state. If DSM changed since, the
	// writes would overwrite something nobody reviewed.
	if !maps.Equal(current.Explicit(dsmshare.LocalUser), prior[dsmshare.LocalUser]) ||
		!maps.Equal(current.Explicit(dsmshare.LocalGroup), prior[dsmshare.LocalGroup]) {
		resp.Diagnostics.AddError("Permissions changed after the plan",
			fmt.Sprintf("The permissions on %q differ from what the plan was made against. Run terraform plan again and review the changes.", share))
		return
	}

	if !principalsExist(current, desired, &resp.Diagnostics) {
		return
	}

	observed, applyErr := apply(ctx, c, share, current, desired, r.data.Budget(readBackBudget))
	if observed != nil {
		setPermissionsState(ctx, &resp.State, resp.Identity, share, *sh.UUID, *observed, &resp.Diagnostics)
	}

	reportApply(&resp.Diagnostics, observed, desired, applyErr)
}

func (r *sharePermissionsResource) Delete(_ context.Context, _ resource.DeleteRequest, resp *resource.DeleteResponse) {
	resp.Diagnostics.AddWarning("Shared folder permissions forgotten, not reset",
		"Terraform no longer manages these permissions. DSM keeps them exactly as they are.")
}

func (r *sharePermissionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("share"), path.Root("share"), req, resp)
}

// readPermissions reads a shared folder's permissions, explaining a custom
// permission the provider cannot manage.
func readPermissions(ctx context.Context, c *client.Client, share string, diags *diag.Diagnostics) (dsmshare.Permissions, bool) {
	perms, err := dsmshare.ReadPermissions(ctx, c, share)

	var custom *dsmshare.CustomPermissionError

	switch {
	case errors.As(err, &custom):
		diags.AddError("Shared folder has a custom permission",
			custom.Error()+". Replace it with a standard permission in DSM, or stop managing this folder's permissions with a "+
				"removed block (lifecycle { destroy = false }), which leaves DSM as it is.")
	case err != nil:
		kit.AddError(diags, "Reading shared folder permissions", err)
	}

	return perms, err == nil
}

// apply writes the steps from current to desired and reads DSM until it shows
// the result. It returns what it last observed, so state can follow DSM even
// when a write fails part way.
func apply(ctx context.Context, c *client.Client, share string, current dsmshare.Permissions, desired map[dsmshare.PrincipalType]dsmshare.Grants, budget time.Duration) (*dsmshare.Permissions, error) {
	var writeErr error

	applied := current
	for _, step := range dsmshare.PlanPermissions(current, desired) {
		if writeErr = dsmshare.WritePermissions(ctx, c, share, applied, step); writeErr != nil {
			break
		}

		applied = applied.Applied(step)
	}

	var observed dsmshare.Permissions

	converged, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		snap, err := dsmshare.ReadPermissions(ctx, c, share)
		if err != nil {
			return false, err
		}

		observed = snap

		// A failed write will not converge; one read is enough to record
		// what DSM holds.
		return writeErr != nil || (maps.Equal(snap.Explicit(dsmshare.LocalUser), desired[dsmshare.LocalUser]) &&
			maps.Equal(snap.Explicit(dsmshare.LocalGroup), desired[dsmshare.LocalGroup])), nil
	})

	switch {
	case err != nil:
		if writeErr != nil {
			return nil, writeErr
		}

		return nil, err
	case writeErr != nil:
		return &observed, writeErr
	case !converged:
		return &observed, kit.Problemf("DSM accepted the permission changes, but shared folder %q did not show them within %s", share, budget)
	}

	return &observed, nil
}

// reportApply reports apply's outcome: a write DSM answered with an error is
// only a warning when DSM shows the desired policy anyway.
func reportApply(diags *diag.Diagnostics, observed *dsmshare.Permissions, desired map[dsmshare.PrincipalType]dsmshare.Grants, err error) {
	switch {
	case err == nil:
	case observed != nil && maps.Equal(observed.Explicit(dsmshare.LocalUser), desired[dsmshare.LocalUser]) &&
		maps.Equal(observed.Explicit(dsmshare.LocalGroup), desired[dsmshare.LocalGroup]):
		kit.AddWarning(diags, "DSM reported an error, but the change took effect", err)
	default:
		kit.AddError(diags, "Writing shared folder permissions", err)
	}
}

// principalsExist reports, as errors, configured principals DSM does not list.
func principalsExist(current dsmshare.Permissions, desired map[dsmshare.PrincipalType]dsmshare.Grants, diags *diag.Diagnostics) bool {
	ok := true

	for _, t := range []dsmshare.PrincipalType{dsmshare.LocalUser, dsmshare.LocalGroup} {
		for _, name := range desired[t].Names() {
			if !current.Has(t, name) {
				attr := "users"
				if t == dsmshare.LocalGroup {
					attr = "groups"
				}

				diags.AddAttributeError(path.Root(attr), "No such principal", fmt.Sprintf("DSM has no %s named %q.", t, name))
				ok = false
			}
		}
	}

	return ok
}

func desiredPolicy(ctx context.Context, m sharePermissionsResourceModel) (map[dsmshare.PrincipalType]dsmshare.Grants, diag.Diagnostics) {
	var diags diag.Diagnostics

	toPolicy := func(v types.Map) dsmshare.Grants {
		p := dsmshare.Grants{}
		if v.IsNull() || v.IsUnknown() {
			return p
		}

		raw := map[string]string{}
		diags.Append(v.ElementsAs(ctx, &raw, false)...)
		maps.Copy(p, raw)

		return p
	}

	return map[dsmshare.PrincipalType]dsmshare.Grants{
		dsmshare.LocalUser:  toPolicy(m.Users),
		dsmshare.LocalGroup: toPolicy(m.Groups),
	}, diags
}

func orNone(a string) string {
	if a == dsmshare.AccessNone {
		return "none"
	}

	return a
}

// setPermissionsState writes the observed policy to state and identity.
func setPermissionsState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, share, uuid string, snap dsmshare.Permissions, diags *diag.Diagnostics) {
	users, d := types.MapValueFrom(ctx, types.StringType, map[string]string(snap.Explicit(dsmshare.LocalUser)))
	diags.Append(d...)

	groups, d := types.MapValueFrom(ctx, types.StringType, map[string]string(snap.Explicit(dsmshare.LocalGroup)))
	diags.Append(d...)

	if diags.HasError() {
		return
	}

	diags.Append(state.Set(ctx, sharePermissionsResourceModel{
		ID:        types.StringValue(share),
		Share:     types.StringValue(share),
		ShareUUID: types.StringValue(uuid),
		Users:     users,
		Groups:    groups,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, sharePermissionsIdentityModel{Share: types.StringValue(share)})...)
	}
}
