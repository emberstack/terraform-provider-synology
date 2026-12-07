package acl

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*aclDataSource)(nil)

// NewACLDataSource returns the synology_acl data source.
func NewACLDataSource() datasource.DataSource {
	return &aclDataSource{}
}

type aclDataSource struct {
	data *kit.ProviderData
}

type aclDataSourceModel struct {
	Path          types.String     `tfsdk:"path"`
	RealPath      types.String     `tfsdk:"real_path"`
	InheritParent types.Bool       `tfsdk:"inherit_parent"`
	ACLMode       types.Bool       `tfsdk:"acl_mode"`
	Entries       []aclEntryRecord `tfsdk:"entries"`
}

type aclEntryRecord struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	Principal     types.String `tfsdk:"principal"`
	Type          types.String `tfsdk:"type"`
	Permissions   types.Set    `tfsdk:"permissions"`
	AppliesTo     types.Set    `tfsdk:"applies_to"`
	NoPropagate   types.Bool   `tfsdk:"no_propagate"`
	Level         types.Int64  `tfsdk:"level"`
}

func (d *aclDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_acl"
}

func (d *aclDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads the Windows ACL of a shared folder, or of a folder or file inside one: its explicit and inherited entries.",
		Attributes: map[string]schema.Attribute{
			"path":           schema.StringAttribute{Description: "Path starting with its shared folder, such as `/media` or `/media/films`.", Required: true},
			"real_path":      schema.StringAttribute{Description: "The path on the volume, such as `/volume1/media/films`.", Computed: true},
			"inherit_parent": schema.BoolAttribute{Description: "The path inherits its parent's entries.", Computed: true},
			"acl_mode":       schema.BoolAttribute{Description: "The path has a Windows ACL.", Computed: true},
			"entries": schema.ListNestedAttribute{
				Description: "Entries in DSM's order: explicit ones (level 0), then inherited ones.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"principal_type": schema.StringAttribute{Description: "`user`, `group`, `owner` or `everyone`.", Computed: true},
					"principal":      schema.StringAttribute{Description: "User or group name; null for `owner` and `everyone`; empty for a principal DSM does not recognise.", Computed: true},
					"type":           schema.StringAttribute{Description: "`allow` or `deny`.", Computed: true},
					"permissions":    schema.SetAttribute{Description: "Permissions, by DSM's names.", ElementType: types.StringType, Computed: true},
					"applies_to":     schema.SetAttribute{Description: "`this_folder`, `child_folders`, `child_files`.", ElementType: types.StringType, Computed: true},
					"no_propagate":   schema.BoolAttribute{Description: "Applies to the direct children only.", Computed: true},
					"level":          schema.Int64Attribute{Description: "0 for an explicit entry; for an inherited one, how many levels up it comes from.", Computed: true},
				}},
			},
		},
	}
}

func (d *aclDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *aclDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var state aclDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	nasPath := state.Path.ValueString()
	if why := client.CheckNASPath(nasPath); why != "" {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		return
	}

	share := client.NASPathSegments(nasPath)[0]

	sh, found, err := dsmshare.Find(ctx, d.data.Client, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found || sh.Volume == nil {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "No such shared folder", fmt.Sprintf("DSM lists no shared folder %q.", share))
		return
	}

	real := *sh.Volume + nasPath

	got, err := dsmacl.Get(ctx, d.data.Client, real)
	if code := client.ErrorCode(err); code == dsmacl.CodeBadPath || code == dsmacl.CodeNoPath {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "No such path", fmt.Sprintf("DSM has no folder or file %q.", nasPath))
		return
	} else if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM ACL", err)
		return
	}

	state.RealPath = types.StringValue(real)
	state.InheritParent = types.BoolValue(got.Inherited)
	state.ACLMode = types.BoolValue(got.IsACL)
	state.Entries = make([]aclEntryRecord, 0, len(got.Entries))

	for _, e := range got.Entries {
		m := fromEntry(e)
		state.Entries = append(state.Entries, aclEntryRecord{
			PrincipalType: m.PrincipalType, Principal: m.Principal, Type: m.Type, Permissions: m.Permissions,
			AppliesTo: m.AppliesTo, NoPropagate: m.NoPropagate, Level: types.Int64Value(e.Level),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
