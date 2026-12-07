package user

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*usersDataSource)(nil)

// NewUsersDataSource returns the synology_users data source.
func NewUsersDataSource() datasource.DataSource {
	return &usersDataSource{}
}

type usersDataSource struct {
	data *kit.ProviderData
}

type usersDataSourceModel struct {
	Users []usersItemModel `tfsdk:"users"`
}

type usersItemModel struct {
	Name        types.String `tfsdk:"name"`
	UID         types.Int64  `tfsdk:"uid"`
	Description types.String `tfsdk:"description"`
	Email       types.String `tfsdk:"email"`
	Expired     types.String `tfsdk:"expired"`

	Disabled             types.Bool   `tfsdk:"disabled"`
	ExpirationDate       types.String `tfsdk:"expiration_date"`
	PasswordNeverExpires types.Bool   `tfsdk:"password_never_expires"`
	TwoFactorEnabled     types.Bool   `tfsdk:"two_factor_enabled"`
}

func (d *usersDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_users"
}

func (d *usersDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every local user. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"users": schema.ListNestedAttribute{
				Description: "Local users, sorted by name.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":        schema.StringAttribute{Description: "User name.", Computed: true},
						"uid":         schema.Int64Attribute{Description: "User ID.", Computed: true},
						"description": schema.StringAttribute{Description: "Description.", Computed: true},
						"email":       schema.StringAttribute{Description: "Email address.", Computed: true},
						"expired":     schema.StringAttribute{Description: "Account state as DSM reports it: `normal`, `now` (disabled), or an expiry date `Y/n/j`.", Computed: true},
						"disabled":    schema.BoolAttribute{Description: "Whether the account is disabled.", Computed: true},
						"expiration_date": schema.StringAttribute{
							Description: "The date the account expires, as `YYYY-MM-DD`, or an empty string when it has none.",
							Computed:    true,
						},
						"password_never_expires": schema.BoolAttribute{Description: "Whether the password is exempt from DSM's password expiry; always true while password expiry is off.", Computed: true},
						"two_factor_enabled":     schema.BoolAttribute{Description: "Whether the account has 2-factor authentication set up.", Computed: true},
					},
				},
			},
		},
	}
}

func (d *usersDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *usersDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	users, err := dsmuser.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM users", err)
		return
	}

	state := usersDataSourceModel{Users: make([]usersItemModel, 0, len(users))}
	for _, u := range users {
		disabled, date := expiryState(u.Expired)
		state.Users = append(state.Users, usersItemModel{
			Disabled:             disabled,
			ExpirationDate:       date,
			PasswordNeverExpires: types.BoolPointerValue(u.PasswordNeverExpires),
			TwoFactorEnabled:     types.BoolPointerValue(u.TwoFactor),

			Name:        types.StringPointerValue(u.Name),
			UID:         types.Int64PointerValue(u.UID),
			Description: types.StringPointerValue(u.Description),
			Email:       types.StringPointerValue(u.Email),
			Expired:     types.StringPointerValue(u.Expired),
		})
	}

	slices.SortFunc(state.Users, func(a, b usersItemModel) int { return strings.Compare(a.Name.ValueString(), b.Name.ValueString()) })

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
