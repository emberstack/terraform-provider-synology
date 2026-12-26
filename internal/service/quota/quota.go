// Package quota holds synology_quota_user and synology_quota_group, the
// resources and the data sources: per-user and per-group quotas on shared
// folders. The user and the group type of each share one implementation,
// which this file holds.
package quota

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	datasourceschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a quota.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*quotaResource)(nil)
	_ resource.ResourceWithImportState    = (*quotaResource)(nil)
	_ resource.ResourceWithIdentity       = (*quotaResource)(nil)
	_ resource.ResourceWithValidateConfig = (*quotaResource)(nil)

	_ datasource.DataSourceWithConfigure = (*quotaDataSource)(nil)
)

// quotaResource is one principal's quota on one shared folder. Both types
// share it; the principal attribute is user or group.
type quotaResource struct {
	kind dsmquota.Kind
	data *kit.ProviderData
}

// quotaModel is the resource's data. The principal's attribute is named after
// the kind, so the model is read and written by path, through attributes.
type quotaModel struct {
	ID        types.String
	Principal types.String
	Share     types.String
	ShareUUID types.String
	LimitMB   types.Int64
}

// attributes pairs each attribute's name with its field in m, to read into,
// and the value the field holds, to write.
func (r *quotaResource) attributes(m *quotaModel) []quotaAttribute {
	return []quotaAttribute{
		{"id", &m.ID, m.ID},
		{r.attr(), &m.Principal, m.Principal},
		{"share", &m.Share, m.Share},
		{"share_uuid", &m.ShareUUID, m.ShareUUID},
		{"limit_mb", &m.LimitMB, m.LimitMB},
	}
}

type quotaAttribute struct {
	name  string
	field any
	value attr.Value
}

// attr is the principal attribute: user or group.
func (r *quotaResource) attr() string { return string(r.kind) }

func (r *quotaResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_quota_" + r.attr()
}

func (r *quotaResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	var who, page, extra string

	switch r.kind {
	case dsmquota.Group:
		who, page = "local group", "Group"
		extra = " DSM applies a group's quota to each of its members, not to the group as a whole."
	default:
		who, page = "local user", "User"
	}

	resp.Schema = schema.Schema{
		Description: fmt.Sprintf("The quota of one %s on one shared folder on a btrfs volume (Control Panel > %s > Edit > Quota). "+
			"Creating refuses a quota DSM already has (import it instead). Destroying removes the quota (DSM's 0, no limit).%s "+
			"Quotas on whole ext4 volumes are not managed.", who, page, extra),
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   fmt.Sprintf("`<%s>:<share>`.", r.attr()),
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			r.attr(): schema.StringAttribute{
				Description:   fmt.Sprintf("Name of the %s. Changing it removes the quota from the old one and sets it on the new one.", who),
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"share": schema.StringAttribute{
				Description:   "Shared folder name. Changing it removes the quota from the old folder and sets it on the new one.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"share_uuid": schema.StringAttribute{
				Description:   "UUID of the shared folder. When the folder is recreated, the quota leaves state with a warning and the next apply sets it again.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"limit_mb": schema.Int64Attribute{
				Description: "Quota in MB (1 GB = 1024 MB), at least 1. To remove the quota, remove the resource.",
				Required:    true,
			},
		},
	}
}

func (r *quotaResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			r.attr(): identityschema.StringAttribute{Description: "Name of the " + r.attr() + ".", RequiredForImport: true},
			"share":  identityschema.StringAttribute{Description: "Shared folder name.", RequiredForImport: true},
		},
	}
}

func (r *quotaResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// get reads the model from a plan or a state.
func (r *quotaResource) get(ctx context.Context, from interface {
	GetAttribute(context.Context, path.Path, any) diag.Diagnostics
}, diags *diag.Diagnostics,
) quotaModel {
	var m quotaModel

	for _, a := range r.attributes(&m) {
		diags.Append(from.GetAttribute(ctx, path.Root(a.name), a.field)...)
	}

	return m
}

func (r *quotaResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit types.Int64
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("limit_mb"), &limit)...)

	if kit.Known(limit) && limit.ValueInt64() < 1 {
		resp.Diagnostics.AddAttributeError(path.Root("limit_mb"), "Invalid quota",
			"Set limit_mb to at least 1 MB. DSM's 0 means no quota: remove the resource instead.")
	}
}

func (r *quotaResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	plan := r.get(ctx, req.Plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c, name, share := r.data.Client, plan.Principal.ValueString(), plan.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("share"), "No such shared folder", fmt.Sprintf("DSM lists no shared folder named %q.", share))
		return
	}

	row, listed, err := dsmquota.Find(ctx, c, r.kind, name, share)

	switch {
	case client.ErrorCode(err) == dsmquota.CodeNotFound:
		resp.Diagnostics.AddAttributeError(path.Root(r.attr()), "No such "+r.attr(), fmt.Sprintf("DSM has no %s named %q.", r.attr(), name))
		return
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM quotas", err)
		return
	case !listed:
		resp.Diagnostics.AddAttributeError(path.Root("share"), "Quota not available on this shared folder",
			fmt.Sprintf("DSM lists no quota for shared folder %q, which happens on a volume without shared-folder quotas, such as an ext4 volume.", share))
		return
	case row.QuotaStatus != nil && *row.QuotaStatus == "incompatible":
		resp.Diagnostics.AddAttributeError(path.Root("share"), "Quota not available on this shared folder",
			fmt.Sprintf("DSM reports quotas as incompatible on the volume of shared folder %q.", share))
		return
	case *row.LimitMB != 0:
		resp.Diagnostics.AddError("Quota already set",
			fmt.Sprintf("The %s %q already has a quota of %d MB on %q. The provider never adopts one; import it with an import block instead.",
				r.attr(), name, *row.LimitMB, share))
		return
	}

	r.write(ctx, plan, *sh.UUID, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *quotaResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c, name, share := r.data.Client, state.Principal.ValueString(), state.Share.ValueString()
	seen := kit.Known(state.ShareUUID)

	remove := func() {
		r.setIdentity(ctx, resp.Identity, name, share, &resp.Diagnostics)
		resp.State.RemoveResource(ctx)
	}

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	switch {
	case !found && seen:
		// The shared folder may be on a degraded or unmounted volume.
		resp.Diagnostics.AddWarning("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list shared folder %q, so the quota of %s %q cannot be read. It stays in state unchanged.", share, r.attr(), name))
		return
	case !found:
		remove()
		return
	case seen && *sh.UUID != state.ShareUUID.ValueString():
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("Shared folder %q has a new UUID, so the quota in state belonged to the folder it replaced. Terraform plans to set it again.", share))
		remove()

		return
	}

	row, listed, err := dsmquota.Find(ctx, c, r.kind, name, share)

	switch {
	case client.ErrorCode(err) == dsmquota.CodeNotFound:
		// The principal is gone, and its quotas with it.
		remove()
		return
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM quotas", err)
		return
	case !listed || *row.LimitMB == 0:
		remove()
		return
	}

	state.ShareUUID, state.LimitMB = types.StringValue(*sh.UUID), types.Int64Value(*row.LimitMB)
	r.setState(ctx, &resp.State, resp.Identity, state, &resp.Diagnostics)
}

func (r *quotaResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	plan := r.get(ctx, req.Plan, &resp.Diagnostics)
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	r.setState(ctx, &resp.State, resp.Identity, state, &resp.Diagnostics)

	sh, found, err := dsmshare.Find(ctx, r.data.Client, state.Share.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found || *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddError("Shared folder is gone or was replaced",
			fmt.Sprintf("DSM no longer lists shared folder %q with the UUID in state. Refresh to see what Terraform plans next.", state.Share.ValueString()))
		return
	}

	r.write(ctx, plan, *sh.UUID, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *quotaResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	state := r.get(ctx, req.State, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c, name, share := r.data.Client, state.Principal.ValueString(), state.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder before delete", err)
		return
	}

	// A missing shared folder has no quota left; a recreated one has a quota
	// this resource never set.
	if !found {
		return
	}

	if *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("Shared folder %q has a new UUID; the quota of %s %q on it is left as it is.", share, r.attr(), name))
		return
	}

	gone := func(err error) bool { return client.ErrorCode(err) == dsmquota.CodeNotFound }

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Removing DSM quota",
		Err:     dsmquota.Set(ctx, c, r.kind, name, share, 0),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			row, listed, err := dsmquota.Find(ctx, c, r.kind, name, share)
			if gone(err) {
				return true, nil
			}

			return !listed || *row.LimitMB == 0, err
		},
		AlreadyDone: gone,
		NotStored:   fmt.Sprintf("The %s %q still has a quota on %q.", r.attr(), name, share),
	})
}

func (r *quotaResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	name, share := "", ""

	if req.ID != "" {
		var ok bool
		if name, share, ok = strings.Cut(req.ID, ":"); !ok || name == "" || share == "" {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import a quota with the ID <%s>:<share>, such as alice:media.", r.attr()))
			return
		}
	} else if req.Identity != nil {
		var n, s types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root(r.attr()), &n)...)
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("share"), &s)...)
		name, share = n.ValueString(), s.ValueString()
	}

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(name+":"+share))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(r.attr()), types.StringValue(name))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("share"), types.StringValue(share))...)
	r.setIdentity(ctx, resp.Identity, name, share, &resp.Diagnostics)
}

// write sets the planned quota and reads DSM back until it shows it; state
// takes what DSM shows, also after a failed write.
func (r *quotaResource) write(ctx context.Context, plan quotaModel, uuid string, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c, name, share, limit := r.data.Client, plan.Principal.ValueString(), plan.Share.ValueString(), plan.LimitMB.ValueInt64()

	var observed *int64

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Setting DSM quota",
		Err:     dsmquota.Set(ctx, c, r.kind, name, share, limit),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			row, listed, err := dsmquota.Find(ctx, c, r.kind, name, share)
			if err != nil || !listed {
				return false, err
			}

			observed = row.LimitMB

			return *row.LimitMB == limit, nil
		},
		NotStored: fmt.Sprintf("DSM accepted the quota of %s %q on %q, but shows a different one.", r.attr(), name, share),
	})

	if observed == nil || *observed == 0 {
		return
	}

	plan.ShareUUID, plan.LimitMB = types.StringValue(uuid), types.Int64Value(*observed)
	r.setState(ctx, state, identity, plan, diags)
}

func (r *quotaResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m quotaModel, diags *diag.Diagnostics) {
	name, share := m.Principal.ValueString(), m.Share.ValueString()
	m.ID = types.StringValue(name + ":" + share)

	for _, a := range r.attributes(&m) {
		diags.Append(state.SetAttribute(ctx, path.Root(a.name), a.value)...)
	}

	r.setIdentity(ctx, identity, name, share, diags)
}

func (r *quotaResource) setIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, name, share string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root(r.attr()), types.StringValue(name))...)
	diags.Append(identity.SetAttribute(ctx, path.Root("share"), types.StringValue(share))...)
}

// quotaDataSource lists one principal's quotas; both types share it.
type quotaDataSource struct {
	kind dsmquota.Kind
	data *kit.ProviderData
}

type quotaRowModel struct {
	Volume       types.String  `tfsdk:"volume"`
	Share        types.String  `tfsdk:"share"`
	LimitMB      types.Int64   `tfsdk:"limit_mb"`
	GroupLimitMB types.Int64   `tfsdk:"group_limit_mb"`
	UsedMB       types.Float64 `tfsdk:"used_mb"`
	QuotaStatus  types.String  `tfsdk:"quota_status"`
}

func (d *quotaDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_quota_" + string(d.kind)
}

func (d *quotaDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	who := "local user"
	if d.kind == dsmquota.Group {
		who = "local group"
	}

	resp.Schema = datasourceschema.Schema{
		Description: fmt.Sprintf("Lists the quotas of one %s: one row per shared folder on a volume with shared-folder quotas. "+
			"A %s DSM does not have is an error.", who, who),
		Attributes: map[string]datasourceschema.Attribute{
			string(d.kind): datasourceschema.StringAttribute{Description: "Name of the " + who + ".", Required: true},
			"quotas": datasourceschema.ListNestedAttribute{
				Description: "Quotas, one per shared folder, in DSM's order.",
				Computed:    true,
				NestedObject: datasourceschema.NestedAttributeObject{Attributes: map[string]datasourceschema.Attribute{
					"volume":   datasourceschema.StringAttribute{Description: "Volume of the shared folder.", Computed: true},
					"share":    datasourceschema.StringAttribute{Description: "Shared folder name.", Computed: true},
					"limit_mb": datasourceschema.Int64Attribute{Description: "Quota in MB; 0 means none.", Computed: true},
					"group_limit_mb": datasourceschema.Int64Attribute{
						Description: "For a user, the limit its groups' quotas give it, in MB, 0 for none; null for a group.",
						Computed:    true,
					},
					"used_mb": datasourceschema.Float64Attribute{
						Description: "For a user, the space it uses on the shared folder, in MB; null for a group.",
						Computed:    true,
					},
					"quota_status": datasourceschema.StringAttribute{Description: "Quota status of the volume: `v1`, `v2` or `incompatible`.", Computed: true},
				}},
			},
		},
	}
}

func (d *quotaDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *quotaDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var name types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(string(d.kind)), &name)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rows, err := dsmquota.Get(ctx, d.data.Client, d.kind, name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM quotas", err)
		return
	}

	out := make([]quotaRowModel, 0, len(rows))
	for _, r := range rows {
		out = append(out, quotaRowModel{
			Volume:       types.StringPointerValue(r.Volume),
			Share:        types.StringPointerValue(r.Share),
			LimitMB:      types.Int64PointerValue(r.LimitMB),
			GroupLimitMB: types.Int64PointerValue(r.GroupLimitMB),
			UsedMB:       types.Float64PointerValue(r.UsedMB),
			QuotaStatus:  types.StringPointerValue(r.QuotaStatus),
		})
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(string(d.kind)), name)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("quotas"), out)...)
}
