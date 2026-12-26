package security

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const dosGroup = "dos_protection"

var (
	_ resource.ResourceWithConfigure      = (*securityDoSProtectionResource)(nil)
	_ resource.ResourceWithIdentity       = (*securityDoSProtectionResource)(nil)
	_ resource.ResourceWithImportState    = (*securityDoSProtectionResource)(nil)
	_ resource.ResourceWithValidateConfig = (*securityDoSProtectionResource)(nil)
)

// NewSecurityDoSProtectionResource returns the
// synology_security_dos_protection resource.
func NewSecurityDoSProtectionResource() resource.Resource {
	return &securityDoSProtectionResource{}
}

type securityDoSProtectionResource struct {
	data *kit.ProviderData
}

type dosModel struct {
	ID       types.String `tfsdk:"id"`
	Adapters types.Map    `tfsdk:"adapters"`
}

func (r *securityDoSProtectionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_dos_protection"
}

func (r *securityDoSProtectionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's DoS protection (Control Panel > Security > Protection), per network interface. DoS protection " +
			"rate-limits new connections on the interface; turning it on for the interface Terraform reaches DSM through can " +
			"slow or drop Terraform's own requests. " +
			"An interface the map leaves out is not managed. " + kit.SettingsDescription(dosGroup),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(dosGroup),
			"adapters": schema.MapAttribute{
				Description: "Whether DoS protection is on, by interface name, such as `eth0` or `pppoe`. Every name must be an " +
					"interface DSM has. Left unset, it shows every interface; empty, it manages none.",
				ElementType:   types.BoolType,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Map{kit.KeepUnset()},
			},
		},
	}
}

func (r *securityDoSProtectionResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(dosGroup)
}

func (r *securityDoSProtectionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// ValidateConfig refuses a null value, which says neither on nor off.
func (r *securityDoSProtectionResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m dosModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	checkMapValues(&resp.Diagnostics, "adapters", m.Adapters, "true or false")
}

// dosStateModel is on, DoS protection by interface as DSM has it, as state:
// the interfaces in managed, or every one when managed is nil.
func dosStateModel(ctx context.Context, on, managed map[string]bool, diags *diag.Diagnostics) dosModel {
	return dosModel{ID: types.StringValue(dosGroup), Adapters: managedMap(ctx, types.BoolType, on, managed, diags)}
}

func (r *securityDoSProtectionResource) apply(ctx context.Context, config dosModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want := mapValues[bool](ctx, config.Adapters, diags)
	if diags.HasError() {
		return
	}

	c := r.data.Client

	on, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[map[string]bool]{
		Kind:   "DoS protection settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, dosGroup) },
		Read:   func(ctx context.Context) (map[string]bool, error) { return dsmsecurity.DoSAdapters(ctx, c) },
		Check: func(_ context.Context, current map[string]bool, diags *diag.Diagnostics) {
			has := slices.Sorted(maps.Keys(current))

			for _, name := range slices.Sorted(maps.Keys(want)) {
				if _, ok := current[name]; !ok {
					diags.AddAttributeError(path.Root("adapters"), "No such interface",
						"DSM has no network interface "+quote(name)+"; it has "+strings.Join(quoteAll(has), ", ")+".")
				}
			}
		},
		Write: func(ctx context.Context, current map[string]bool) (bool, error) {
			if mapShows(current, want) {
				return false, nil
			}

			// DSM's Control Panel always writes every interface.
			all := maps.Clone(current)
			maps.Copy(all, want)

			return true, dsmsecurity.SetDoS(ctx, c, all)
		},
		Shows: func(on map[string]bool) bool { return mapShows(on, want) },
	})
	if !ok {
		return
	}

	m := dosStateModel(ctx, on, want, diags)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, dosGroup, diags)
}

func (r *securityDoSProtectionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config dosModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityDoSProtectionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior dosModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	on, err := dsmsecurity.DoSAdapters(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM DoS protection settings", err)
		return
	}

	// After an import every interface shows; afterwards the ones in state.
	m := dosStateModel(ctx, on, mapValues[bool](ctx, prior.Adapters, &resp.Diagnostics), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, dosGroup, &resp.Diagnostics)
}

func (r *securityDoSProtectionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config dosModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityDoSProtectionResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *securityDoSProtectionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, dosGroup, req, resp)
}
