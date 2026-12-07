package user

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*userDataSource)(nil)

// NewUserDataSource returns the synology_user data source.
func NewUserDataSource() datasource.DataSource {
	return &userDataSource{}
}

type userDataSource struct {
	data *kit.ProviderData
}

type userDataSourceModel struct {
	Name                   types.String `tfsdk:"name"`
	UID                    types.Int64  `tfsdk:"uid"`
	Description            types.String `tfsdk:"description"`
	Email                  types.String `tfsdk:"email"`
	Expired                types.String `tfsdk:"expired"`
	Disabled               types.Bool   `tfsdk:"disabled"`
	ExpirationDate         types.String `tfsdk:"expiration_date"`
	CannotChangePassword   types.Bool   `tfsdk:"cannot_change_password"`
	PasswordNeverExpires   types.Bool   `tfsdk:"password_never_expires"`
	PasswordLastChanged    types.String `tfsdk:"password_last_changed"`
	PasswordChangeRequired types.Bool   `tfsdk:"password_change_required"`
	InvitationPending      types.Bool   `tfsdk:"invitation_pending"`
	TwoFactorEnabled       types.Bool   `tfsdk:"two_factor_enabled"`
	Groups                 types.Set    `tfsdk:"groups"`
}

func (d *userDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user"
}

func (d *userDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one local user: its account settings and its groups. A user DSM does not have is an error. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"name":        schema.StringAttribute{Description: "User name, exactly as DSM lists it.", Required: true},
			"uid":         schema.Int64Attribute{Description: "User ID.", Computed: true},
			"description": schema.StringAttribute{Description: "Description.", Computed: true},
			"email":       schema.StringAttribute{Description: "Email address.", Computed: true},
			"expired":     schema.StringAttribute{Description: "Account state as DSM reports it: `normal`, `now` (disabled), or an expiry date `Y/n/j`.", Computed: true},
			"disabled":    schema.BoolAttribute{Description: "Whether the account is disabled.", Computed: true},
			"expiration_date": schema.StringAttribute{
				Description: "The date the account expires, as `YYYY-MM-DD`, or an empty string when it has none.",
				Computed:    true,
			},
			"cannot_change_password": schema.BoolAttribute{Description: "Whether the user is barred from changing their own password.", Computed: true},
			"password_never_expires": schema.BoolAttribute{Description: "Whether the password is exempt from DSM's password expiry; always true while password expiry is off.", Computed: true},
			"password_last_changed": schema.StringAttribute{
				Description: "The date the password last changed, as `YYYY-MM-DD` (UTC), or null when DSM records none, as for a password the user must change.",
				Computed:    true,
			},
			"password_change_required": schema.BoolAttribute{Description: "Whether the user must change the password at the next sign-in.", Computed: true},
			"invitation_pending":       schema.BoolAttribute{Description: "Whether the user was invited and has not set a password yet.", Computed: true},
			"two_factor_enabled":       schema.BoolAttribute{Description: "Whether the account has 2-factor authentication set up.", Computed: true},
			"groups": schema.SetAttribute{
				Description: "The local groups the user is a member of, `users` included.",
				ElementType: types.StringType,
				Computed:    true,
			},
		},
	}
}

func (d *userDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *userDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config userDataSourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := config.Name.ValueString()

	o, found, err := findUser(ctx, d.data.Client, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM user", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such user", fmt.Sprintf("DSM has no local user named exactly %q.", name))
		return
	}

	u, detail := o.user, o.detail
	disabled, date := expiryState(u.Expired)

	state := userDataSourceModel{
		Name:                 types.StringValue(name),
		UID:                  types.Int64PointerValue(u.UID),
		Description:          types.StringPointerValue(u.Description),
		Email:                types.StringPointerValue(u.Email),
		Expired:              types.StringPointerValue(u.Expired),
		Disabled:             disabled,
		ExpirationDate:       date,
		CannotChangePassword: types.BoolPointerValue(detail.CannotChangePassword),
		PasswordNeverExpires: types.BoolPointerValue(u.PasswordNeverExpires),
		InvitationPending:    types.BoolPointerValue(detail.PasswordPending),
		TwoFactorEnabled:     types.BoolPointerValue(u.TwoFactor),
		PasswordLastChanged:  types.StringNull(),
	}

	if days := detail.PasswordLastChange; days != nil {
		state.PasswordChangeRequired = types.BoolValue(*days == 0)
		if *days > 0 {
			state.PasswordLastChanged = types.StringValue(time.Unix(*days*86400, 0).UTC().Format(dsmuser.ExpiryDateLayout))
		}
	}

	groups := slices.Clone(detail.MemberOf)
	if groups == nil {
		groups = []string{}
	}

	set, diags := types.SetValueFrom(ctx, types.StringType, groups)
	resp.Diagnostics.Append(diags...)
	state.Groups = set

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
