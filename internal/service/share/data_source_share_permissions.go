package share

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*sharePermissionsDataSource)(nil)

// NewSharePermissionsDataSource returns the synology_share_permissions data
// source.
func NewSharePermissionsDataSource() datasource.DataSource {
	return &sharePermissionsDataSource{}
}

type sharePermissionsDataSource struct {
	data *kit.ProviderData
}

type sharePermissionsDataSourceModel struct {
	Share  types.String           `tfsdk:"share"`
	Users  []principalAccessModel `tfsdk:"users"`
	Groups []principalAccessModel `tfsdk:"groups"`
}

type principalAccessModel struct {
	Name      types.String `tfsdk:"name"`
	Access    types.String `tfsdk:"access"`
	Effective types.String `tfsdk:"effective"`
	Custom    types.Bool   `tfsdk:"custom"`
	Admin     types.Bool   `tfsdk:"admin"`
}

func (d *sharePermissionsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_permissions"
}

func (d *sharePermissionsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	principal := schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
		"name": schema.StringAttribute{Description: "User or group name.", Computed: true},
		"access": schema.StringAttribute{
			Description: "Explicit permission on the shared folder: `none`, `read_only`, `read_write` or `deny`.",
			Computed:    true,
		},
		"effective": schema.StringAttribute{
			Description: "For a user, the access DSM computes from the explicit permission, group memberships and the ACL: " +
				"`read_write`, `read_only`, `none`, or DSM's own value when it is another one. Null for a group: DSM computes none.",
			Computed: true,
		},
		"custom": schema.BoolAttribute{
			Description: "The principal has a custom (advanced) permission the four access levels cannot express; " +
				"`synology_share_permissions` the resource refuses such a shared folder.",
			Computed: true,
		},
		"admin": schema.BoolAttribute{Description: "DSM marks the principal as an administrator.", Computed: true},
	}}

	resp.Schema = schema.Schema{
		Description: "Reads the permissions of one shared folder for every local user and local group, explicit and effective. " +
			"Unlike the `synology_share_permissions` resource, it reports custom permissions instead of refusing them.",
		Attributes: map[string]schema.Attribute{
			"share":  schema.StringAttribute{Description: "Shared folder name.", Required: true},
			"users":  schema.ListNestedAttribute{Description: "Every local user, sorted as DSM lists them.", Computed: true, NestedObject: principal},
			"groups": schema.ListNestedAttribute{Description: "Every local group, sorted as DSM lists them.", Computed: true, NestedObject: principal},
		},
	}
}

func (d *sharePermissionsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *sharePermissionsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state sharePermissionsDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, t := range dsmshare.PrincipalTypes {
		principals, err := dsmshare.ReadPrincipalAccess(ctx, d.data.Client, state.Share.ValueString(), t)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM shared-folder permissions", err)
			return
		}

		out := make([]principalAccessModel, 0, len(principals))
		for _, p := range principals {
			out = append(out, principalAccessModel{
				Name:      types.StringValue(p.Name),
				Access:    types.StringValue(accessName(p.Access)),
				Effective: effective(t, p.Effective),
				Custom:    types.BoolValue(p.Custom),
				Admin:     types.BoolPointerValue(p.Admin),
			})
		}

		if t == dsmshare.LocalUser {
			state.Users = out
		} else {
			state.Groups = out
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// effective maps DSM's inherit value to the provider's access names. DSM
// answers - for every group, whatever its access, so a group has none.
func effective(t dsmshare.PrincipalType, v *string) types.String {
	if v == nil || t == dsmshare.LocalGroup {
		return types.StringNull()
	}

	switch *v {
	case "rw":
		return types.StringValue(dsmshare.AccessReadWrite)
	case "ro":
		return types.StringValue(dsmshare.AccessReadOnly)
	case "-":
		return types.StringValue("none")
	default:
		return types.StringValue(*v)
	}
}
