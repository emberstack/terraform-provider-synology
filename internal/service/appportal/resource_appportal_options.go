package appportal

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// optionsGroup is the options' import ID.
const optionsGroup = "appportal_options"

var (
	_ resource.ResourceWithConfigure   = (*optionsResource)(nil)
	_ resource.ResourceWithImportState = (*optionsResource)(nil)
	_ resource.ResourceWithIdentity    = (*optionsResource)(nil)
)

// NewAppPortalOptionsResource returns the synology_appportal_options
// resource.
func NewAppPortalOptionsResource() resource.Resource {
	return &optionsResource{}
}

type optionsResource struct {
	data *kit.ProviderData
}

type optionsModel struct {
	ID           types.String `tfsdk:"id"`
	ShowTitleBar types.Bool   `tfsdk:"show_title_bar"`
}

func (r *optionsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_options"
}

func (r *optionsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The options of DSM's Login Portal for applications (Control Panel > Login Portal > Applications). " +
			kit.SettingsDescription(optionsGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(optionsGroup),
			"show_title_bar": schema.BoolAttribute{
				Description: "Whether an application opened through its alias or port shows DSM's title bar; DSM's checkbox is " +
					"\"Remove banner\", its inverse.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
		},
	}
}

func (r *optionsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(optionsGroup)
}

func (r *optionsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *optionsResource) apply(ctx context.Context, config optionsModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	shows := func(o dsmappportal.Options) bool {
		return config.ShowTitleBar.IsNull() || *o.ShowTitleBar == config.ShowTitleBar.ValueBool()
	}

	options, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmappportal.Options]{
		Kind:   "login portal options",
		Budget: r.data.Budget(readBackBudget),
		Read:   func(ctx context.Context) (dsmappportal.Options, error) { return dsmappportal.GetOptions(ctx, c) },
		Write: func(ctx context.Context, current dsmappportal.Options) (bool, error) {
			if shows(current) {
				return false, nil
			}

			return true, dsmappportal.SetOptions(ctx, c, config.ShowTitleBar.ValueBool())
		},
		Shows: shows,
	})
	if !ok {
		return
	}

	diags.Append(state.Set(ctx, optionsModel{ID: types.StringValue(optionsGroup), ShowTitleBar: types.BoolPointerValue(options.ShowTitleBar)})...)
	kit.SetSettingsIdentity(ctx, identity, optionsGroup, diags)
}

func (r *optionsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config optionsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *optionsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	options, err := dsmappportal.GetOptions(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM login portal options", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, optionsModel{ID: types.StringValue(optionsGroup), ShowTitleBar: types.BoolPointerValue(options.ShowTitleBar)})...)
	kit.SetSettingsIdentity(ctx, resp.Identity, optionsGroup, &resp.Diagnostics)
}

func (r *optionsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config optionsModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's options as they are.
func (r *optionsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *optionsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, optionsGroup, req, resp)
}
