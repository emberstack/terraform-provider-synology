package pkgcenter

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const (
	settingsGroup = "package_center"
	settingsKind  = "Package Center settings"
	// settingsLock serialises writes to the setting group.
	settingsLock = "SYNO.Core.Package.Setting"
	// settingsBudget bounds how long a settings write waits to show.
	settingsBudget = 30 * time.Second
)

var (
	_ resource.ResourceWithConfigure      = (*packageSettingsResource)(nil)
	_ resource.ResourceWithIdentity       = (*packageSettingsResource)(nil)
	_ resource.ResourceWithImportState    = (*packageSettingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*packageSettingsResource)(nil)
)

// NewPackageSettingsResource returns the synology_package_settings resource.
func NewPackageSettingsResource() resource.Resource {
	return &packageSettingsResource{}
}

type packageSettingsResource struct {
	data *kit.ProviderData
}

type packageSettingsModel struct {
	ID              types.String `tfsdk:"id"`
	NotifyOnDesktop types.Bool   `tfsdk:"notify_on_desktop"`
	AutoUpdate      types.String `tfsdk:"auto_update"`
}

func (r *packageSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_package_settings"
}

func (r *packageSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Package Center's settings (Package Center > Settings). The provider manages whether Package Center's " +
			"notifications show on the DSM desktop and the automatic-update policy; the update channel, email notifications and " +
			"per-package update choices are left as they are, and only the settings configured here are sent. " +
			kit.SettingsDescription(settingsGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(settingsGroup),
			"notify_on_desktop": schema.BoolAttribute{
				Description:   "Whether DSM shows Package Center's notifications, such as available updates, on the desktop.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"auto_update": schema.StringAttribute{
				Description: "Package Center's automatic-update policy (Package Center > Settings > Auto-update): `off` disables " +
					"automatic updates, `important` updates every package to its important versions, which fix critical bugs or " +
					"security vulnerabilities, and `all` updates every package to its latest version. DSM's `custom` policy, " +
					"chosen per package, is shown as `custom` and cannot be configured; configuring another policy replaces it.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
		},
	}
}

func (r *packageSettingsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(settingsGroup)
}

func (r *packageSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *packageSettingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config packageSettingsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.AutoUpdate; !v.IsNull() && !v.IsUnknown() {
		switch dsmpkgcenter.AutoUpdate(v.ValueString()) {
		case dsmpkgcenter.AutoUpdateOff, dsmpkgcenter.AutoUpdateImportant, dsmpkgcenter.AutoUpdateAll:
		default:
			resp.Diagnostics.AddAttributeError(path.Root("auto_update"), "Invalid auto_update",
				fmt.Sprintf("auto_update must be \"off\", \"important\" or \"all\"; got %q.", v.ValueString()))
		}
	}
}

// change returns what makes s show every setting config sets; it carries
// nothing when s already does.
func change(s dsmpkgcenter.Settings, config packageSettingsModel) dsmpkgcenter.SettingsChange {
	var ch dsmpkgcenter.SettingsChange

	if v := config.NotifyOnDesktop; !v.IsNull() && s.NotifyOnDesktop != v.ValueBool() {
		ch.NotifyOnDesktop = v.ValueBoolPointer()
	}

	if v := config.AutoUpdate; !v.IsNull() && s.AutoUpdate != dsmpkgcenter.AutoUpdate(v.ValueString()) {
		ch.AutoUpdate = dsmpkgcenter.AutoUpdate(v.ValueString())
	}

	return ch
}

func (r *packageSettingsResource) apply(ctx context.Context, config packageSettingsModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmpkgcenter.Settings]{
		Kind:   settingsKind,
		Budget: r.data.Budget(settingsBudget),
		Lock:   func() func() { return dsm.Serialize(c, settingsLock) },
		Read:   func(ctx context.Context) (dsmpkgcenter.Settings, error) { return dsmpkgcenter.GetSettings(ctx, c) },
		Write: func(ctx context.Context, current dsmpkgcenter.Settings) (bool, error) {
			ch := change(current, config)
			if ch == (dsmpkgcenter.SettingsChange{}) {
				return false, nil
			}

			return true, dsmpkgcenter.SetSettings(ctx, c, ch)
		},
		Shows: func(s dsmpkgcenter.Settings) bool { return change(s, config) == dsmpkgcenter.SettingsChange{} },
	})
	if !ok {
		return
	}

	diags.Append(state.Set(ctx, settingsModel(s))...)
	kit.SetSettingsIdentity(ctx, identity, settingsGroup, diags)
}

func settingsModel(s dsmpkgcenter.Settings) packageSettingsModel {
	m := packageSettingsModel{ID: types.StringValue(settingsGroup), NotifyOnDesktop: types.BoolValue(s.NotifyOnDesktop), AutoUpdate: types.StringNull()}
	if s.AutoUpdate != "" {
		m.AutoUpdate = types.StringValue(string(s.AutoUpdate))
	}

	return m
}

func (r *packageSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config packageSettingsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *packageSettingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	s, err := dsmpkgcenter.GetSettings(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+settingsKind, err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, settingsModel(s))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, settingsGroup, &resp.Diagnostics)
}

func (r *packageSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config packageSettingsModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's settings as they are.
func (r *packageSettingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *packageSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, settingsGroup, req, resp)
}
