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
	_ resource.ResourceWithConfigure   = (*dosResource)(nil)
	_ resource.ResourceWithIdentity    = (*dosResource)(nil)
	_ resource.ResourceWithImportState = (*dosResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*dosResource)(nil)
)

// NewSecurityDoSProtectionResource returns the
// synology_security_dos_protection resource.
func NewSecurityDoSProtectionResource() resource.Resource {
	return &dosResource{}
}

type dosResource struct {
	data *kit.ProviderData
}

type dosModel struct {
	ID       types.String `tfsdk:"id"`
	Adapters types.Map    `tfsdk:"adapters"`
}

func (r *dosResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_dos_protection"
}

func (r *dosResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's DoS protection (Control Panel > Security > Protection), per network interface. DoS protection " +
			"rate-limits new connections on the interface; turning it on for the interface Terraform reaches DSM through can " +
			"slow or drop Terraform's own requests, and the plan warns whenever it turns it on. " +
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

func (r *dosResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(dosGroup)
}

func (r *dosResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// dosState is what DSM has: whether DoS protection is on, by interface.
type dosState struct {
	on map[string]bool
}

func (r *dosResource) read(ctx context.Context) (dosState, error) {
	c := r.data.Client

	names, err := dsmsecurity.DoSAdapters(ctx, c)
	if err != nil {
		return dosState{}, err
	}

	on, err := dsmsecurity.DoS(ctx, c, names)
	if err != nil {
		return dosState{}, err
	}

	return dosState{on: on}, nil
}

func (s dosState) names() []string { return slices.Sorted(maps.Keys(s.on)) }

// toState shows the interfaces in keys, or every interface without filter,
// as after an import. An interface DSM no longer has drops out.
func (s dosState) toState(ctx context.Context, filter bool, keys []string, diags *diag.Diagnostics) dosModel {
	shown := map[string]bool{}

	for name, on := range s.on {
		if !filter || slices.Contains(keys, name) {
			shown[name] = on
		}
	}

	m, d := types.MapValueFrom(ctx, types.BoolType, shown)
	diags.Append(d...)

	return dosModel{ID: types.StringValue(dosGroup), Adapters: m}
}

func mapKeys(ctx context.Context, m types.Map, diags *diag.Diagnostics) (map[string]bool, bool) {
	if !known(m) {
		return nil, false
	}

	out := map[string]bool{}
	diags.Append(m.ElementsAs(ctx, &out, false)...)

	return out, true
}

func (r *dosResource) apply(ctx context.Context, config dosModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want, configured := mapKeys(ctx, config.Adapters, diags)
	if diags.HasError() {
		return
	}

	c := r.data.Client

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dosState]{
		Kind:   "DoS protection settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, dosGroup) },
		Read:   r.read,
		Write: func(ctx context.Context, cur dosState) (bool, error) {
			changed := false

			for _, name := range slices.Sorted(maps.Keys(want)) {
				have, ok := cur.on[name]
				if !ok {
					diags.AddAttributeError(path.Root("adapters"), "No such interface",
						"DSM has no network interface "+quote(name)+"; it has "+strings.Join(quoteAll(cur.names()), ", ")+".")

					return false, nil
				}

				if have != want[name] {
					changed = true
				}
			}

			if !changed {
				return false, nil
			}

			// DSM's Control Panel always writes every interface.
			all := maps.Clone(cur.on)
			maps.Copy(all, want)

			return true, dsmsecurity.SetDoS(ctx, c, cur.names(), all)
		},
		Shows: func(s dosState) bool {
			for name, on := range want {
				if have, ok := s.on[name]; !ok || have != on {
					return false
				}
			}

			return true
		},
	})
	if !ok {
		return
	}

	m := s.toState(ctx, configured, slices.Sorted(maps.Keys(want)), diags)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, dosGroup, diags)
}

func (r *dosResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config dosModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *dosResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior dosModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	s, err := r.read(ctx)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM DoS protection settings", err)
		return
	}

	// After an import every interface shows; afterwards the ones in state.
	have, ok := mapKeys(ctx, prior.Adapters, &resp.Diagnostics)

	m := s.toState(ctx, ok, slices.Sorted(maps.Keys(have)), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, dosGroup, &resp.Diagnostics)
}

func (r *dosResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config dosModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *dosResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

// ModifyPlan warns when the plan turns DoS protection on for an interface:
// if Terraform reaches DSM through it, Terraform's own requests may be
// slowed or dropped. On create every interface configured on is named, as
// DSM is not read until the apply.
func (r *dosResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, state dosModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if resp.Diagnostics.HasError() {
		return
	}

	want, ok := mapKeys(ctx, plan.Adapters, &resp.Diagnostics)
	if !ok {
		return
	}

	have, _ := mapKeys(ctx, state.Adapters, &resp.Diagnostics)

	var turned []string

	for _, name := range slices.Sorted(maps.Keys(want)) {
		if want[name] && !have[name] {
			turned = append(turned, quote(name))
		}
	}

	if len(turned) > 0 {
		resp.Diagnostics.AddWarning("DoS protection turned on",
			"DoS protection is to be on for "+strings.Join(turned, ", ")+". If Terraform reaches DSM through one of these "+
				"interfaces, Terraform's own requests may be slowed or dropped.")
	}
}

func (r *dosResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, dosGroup, req, resp)
}
