package appportal

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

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
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*applicationResource)(nil)
	_ resource.ResourceWithImportState    = (*applicationResource)(nil)
	_ resource.ResourceWithIdentity       = (*applicationResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*applicationResource)(nil)
	_ resource.ResourceWithValidateConfig = (*applicationResource)(nil)
)

// aliasPattern is what DSM accepts as an alias: 2-20 letters, digits, "-"
// and "_", not starting or ending with "-" or "_".
var aliasPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9_-]{0,18}[A-Za-z0-9])$`)

// dsmPaths are the top-level paths DSM serves itself at: its Web API, which
// the provider calls, and its desktop. An alias is served at /<alias>, so
// one of these could shadow DSM.
var dsmPaths = []string{"webapi", "webman"}

// NewAppPortalApplicationResource returns the synology_appportal_application
// resource.
func NewAppPortalApplicationResource() resource.Resource {
	return &applicationResource{}
}

type applicationResource struct {
	data *kit.ProviderData
}

type applicationModel struct {
	ID               types.String `tfsdk:"id"`
	ApplicationID    types.String `tfsdk:"application_id"`
	Alias            types.String `tfsdk:"alias"`
	DisplayName      types.String `tfsdk:"display_name"`
	DefaultAlias     types.String `tfsdk:"default_alias"`
	DefaultHTTPPort  types.Int64  `tfsdk:"default_http_port"`
	DefaultHTTPSPort types.Int64  `tfsdk:"default_https_port"`
}

type applicationIdentityModel struct {
	ApplicationID types.String `tfsdk:"application_id"`
}

func (r *applicationResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_application"
}

func (r *applicationResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true, PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()}}
	}

	resp.Schema = schema.Schema{
		Description: "The login portal alias of one DSM application (Control Panel > Login Portal > Applications), such as File " +
			"Station's: with alias `files`, DSM serves the application at `https://<DSM address>:<DSM port>/files`. The application's own " +
			"ports and domain are not managed: they open new listeners on DSM's web server, which the provider does not do. An alias " +
			"left unset is not managed: Terraform shows what DSM has and never changes it. Import with the application's id. " +
			"Destroying the resource leaves DSM's settings as they are.",
		Attributes: map[string]schema.Attribute{
			"id": computed("The application's id, as `application_id`."),
			"application_id": schema.StringAttribute{
				Description:   "DSM's id for the application, such as `SYNO.SDS.App.FileStation3.Instance` for File Station; `synology_appportal_applications` lists them. Changing it replaces the resource.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"alias": schema.StringAttribute{
				Description: "The path DSM serves the application at, 2-20 letters, digits, `-` and `_`, not starting or ending with " +
					"`-` or `_`, not another application's alias or suggested alias, and not one of DSM's own paths (`webapi`, `webman`). " +
					"An empty string removes the alias.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
			"display_name":  computed("The application's name, as DSM shows it."),
			"default_alias": computed("The alias DSM suggests for the application."),
			"default_http_port": schema.Int64Attribute{
				Description: "The HTTP port DSM suggests for the application.", Computed: true,
			},
			"default_https_port": schema.Int64Attribute{
				Description: "The HTTPS port DSM suggests for the application.", Computed: true,
			},
		},
	}
}

func (r *applicationResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"application_id": identityschema.StringAttribute{Description: "DSM's id for the application.", RequiredForImport: true},
		},
	}
}

func (r *applicationResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *applicationResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config applicationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Alias; known(v) && v.ValueString() != "" && !aliasPattern.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("alias"), "Invalid alias",
			"An alias has 2-20 letters, digits, \"-\" and \"_\", and does not start or end with \"-\" or \"_\". Use \"\" to remove it.")
	}

	if v := config.Alias; known(v) && slices.ContainsFunc(dsmPaths, func(p string) bool { return strings.EqualFold(p, v.ValueString()) }) {
		resp.Diagnostics.AddAttributeError(path.Root("alias"), "Alias is one of DSM's own paths",
			fmt.Sprintf("DSM serves its Web API at /webapi and its desktop at /webman. An application served at /%s could take the "+
				"requests the provider and DSM's users send there, so the provider refuses it.", v.ValueString()))
	}
}

func (r *applicationResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.data == nil {
		return
	}

	var plan applicationModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !known(plan.ApplicationID) {
		return
	}

	plan.ID = plan.ApplicationID
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), plan.ID)...)

	if !req.State.Raw.IsNull() && req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	r.check(ctx, r.data.Client, plan, &resp.Diagnostics)
}

// check reports an application DSM does not list, and an alias another
// application has or DSM suggests for it.
func (r *applicationResource) check(ctx context.Context, c *client.Client, plan applicationModel, diags *diag.Diagnostics) {
	apps, err := dsmappportal.Applications(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM applications", err)
		return
	}

	id := plan.ApplicationID.ValueString()
	listed := false

	for _, a := range apps {
		if a.ID == id {
			listed = true
			continue
		}

		if alias := plan.Alias.ValueString(); known(plan.Alias) && alias != "" && (dsmStr(a.Alias) == alias || dsmStr(a.DefaultAlias) == alias) {
			diags.AddAttributeError(path.Root("alias"), "Alias is taken",
				fmt.Sprintf("Application %q uses or keeps the alias %q.", a.DisplayName, alias))
		}
	}

	if !listed {
		diags.AddAttributeError(path.Root("application_id"), "No such application",
			fmt.Sprintf("DSM lists no application %q in its login portal; the synology_appportal_applications data source lists those it has.", id))
	}
}

// findApplication reads the application id from DSM's list.
func findApplication(ctx context.Context, c *client.Client, id string) (dsmappportal.Application, bool, error) {
	apps, err := dsmappportal.Applications(ctx, c)
	if err != nil {
		return dsmappportal.Application{}, false, err
	}

	for _, a := range apps {
		if a.ID == id {
			return a, true, nil
		}
	}

	return dsmappportal.Application{}, false, nil
}

func (r *applicationResource) apply(ctx context.Context, config applicationModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client
	id := config.ApplicationID.ValueString()

	r.check(ctx, c, config, diags)
	if diags.HasError() {
		return
	}

	shows := func(a dsmappportal.Application) bool {
		return config.Alias.IsNull() || dsmStr(a.Alias) == config.Alias.ValueString()
	}

	app, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmappportal.Application]{
		Kind:   "application alias",
		Budget: r.data.Budget(readBackBudget),
		Read: func(ctx context.Context) (dsmappportal.Application, error) {
			return dsmappportal.GetApplication(ctx, c, id)
		},
		Write: func(ctx context.Context, current dsmappportal.Application) (bool, error) {
			if shows(current) {
				return false, nil
			}

			var alias *string
			if v := config.Alias.ValueString(); v != "" {
				alias = &v
			}

			return true, dsmappportal.SetAlias(ctx, c, current, alias)
		},
		Shows: shows,
	})
	if !ok {
		return
	}

	r.save(ctx, state, identity, app, diags)
}

func (r *applicationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config applicationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *applicationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state applicationModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ApplicationID.ValueString()
	if id == "" {
		id = state.ID.ValueString()
	}

	c := r.data.Client

	if _, found, err := findApplication(ctx, c, id); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM applications", err)
		return
	} else if !found {
		// Its package was removed.
		resp.State.RemoveResource(ctx)
		return
	}

	app, err := dsmappportal.GetApplication(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM application", err)
		return
	}

	r.save(ctx, &resp.State, resp.Identity, app, &resp.Diagnostics)
}

func (r *applicationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config applicationModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves the application's settings as they are.
func (r *applicationResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *applicationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("application_id"), path.Root("application_id"), req, resp)
}

func (r *applicationResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, a dsmappportal.Application, diags *diag.Diagnostics) {
	m := applicationModel{
		ID:               types.StringValue(a.ID),
		ApplicationID:    types.StringValue(a.ID),
		Alias:            types.StringValue(dsmStr(a.Alias)),
		DisplayName:      types.StringValue(a.DisplayName),
		DefaultAlias:     types.StringPointerValue(a.DefaultAlias),
		DefaultHTTPPort:  types.Int64PointerValue(a.DefaultHTTPPort),
		DefaultHTTPSPort: types.Int64PointerValue(a.DefaultHTTPSPort),
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, applicationIdentityModel{ApplicationID: types.StringValue(a.ID)})...)
	}
}
