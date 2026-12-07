package security

import (
	"context"
	"maps"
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
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*alertResource)(nil)
	_ resource.ResourceWithIdentity       = (*alertResource)(nil)
	_ resource.ResourceWithImportState    = (*alertResource)(nil)
	_ resource.ResourceWithValidateConfig = (*alertResource)(nil)
)

// NewSecurityAdvisorAlertResource returns the
// synology_security_advisor_alert resource.
func NewSecurityAdvisorAlertResource() resource.Resource {
	return &alertResource{}
}

type alertResource struct {
	data *kit.ProviderData
}

type alertModel struct {
	ID         types.String `tfsdk:"id"`
	Analyzer   types.String `tfsdk:"analyzer"`
	Label      types.String `tfsdk:"label"`
	Thresholds types.Map    `tfsdk:"thresholds"`
}

func (r *alertResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_advisor_alert"
}

func (r *alertResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The thresholds of one of Security Advisor's real-time checks, such as the brute-force check " +
			"(`brute_force_attack`, `BruteForceAttack`), which alerts after `thresh_fails` failed sign-ins within " +
			"`thresh_minutes` minutes. The check always exists, so nothing is created or deleted: a threshold left unset is not " +
			"managed, and destroying the resource leaves DSM's thresholds as they are. Import with the ID `<analyzer>/<label>`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<analyzer>/<label>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"analyzer": schema.StringAttribute{
				Description:   "The check's analyzer, as DSM names it, such as `brute_force_attack`. Changing it manages another check.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"label": schema.StringAttribute{
				Description:   "The check's label, as DSM names it, such as `BruteForceAttack`. Changing it manages another check.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"thresholds": schema.MapAttribute{
				Description: "The check's thresholds by DSM's name, such as `thresh_fails` and `thresh_minutes`, each at least 1. " +
					"Every name must be one the check has. Left unset, it shows every threshold; empty, it manages none.",
				ElementType:   types.Int64Type,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Map{kit.KeepUnset()},
			},
		},
	}
}

func (r *alertResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"analyzer": identityschema.StringAttribute{Description: "The check's analyzer.", RequiredForImport: true},
			"label":    identityschema.StringAttribute{Description: "The check's label.", RequiredForImport: true},
		},
	}
}

func (r *alertResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func int64Map(ctx context.Context, m types.Map, diags *diag.Diagnostics) (map[string]int64, bool) {
	if !known(m) {
		return nil, false
	}

	out := map[string]int64{}
	diags.Append(m.ElementsAs(ctx, &out, false)...)

	return out, true
}

func (r *alertResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m alertModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, a := range []struct {
		name string
		v    types.String
	}{{"analyzer", m.Analyzer}, {"label", m.Label}} {
		if known(a.v) && (a.v.ValueString() == "" || strings.Contains(a.v.ValueString(), "/")) {
			resp.Diagnostics.AddAttributeError(path.Root(a.name), "Invalid "+a.name, a.name+" must be DSM's name for the check, without a slash.")
		}
	}

	if values, ok := int64Map(ctx, m.Thresholds, &resp.Diagnostics); ok {
		for _, k := range slices.Sorted(maps.Keys(values)) {
			if values[k] < 1 {
				resp.Diagnostics.AddAttributeError(path.Root("thresholds").AtMapKey(k), "Invalid threshold", "Each threshold must be at least 1.")
			}
		}
	}
}

// findCheck reads the check list of the baseline in force and returns the
// check analyzer/label with its thresholds.
func findCheck(ctx context.Context, c *client.Client, analyzer, label string) (dsmsecurity.CheckItem, error) {
	a, err := dsmsecurity.GetAdvisor(ctx, c)
	if err != nil {
		return dsmsecurity.CheckItem{}, err
	}

	baseline := "custom"
	if a.Baseline != nil && *a.Baseline != "" {
		baseline = *a.Baseline
	}

	items, err := dsmsecurity.Checklist(ctx, c, baseline)
	if err != nil {
		return dsmsecurity.CheckItem{}, err
	}

	var withThresholds []string

	for _, item := range items {
		if item.Analyzer == analyzer && item.Label == label && item.Config != nil {
			return item, nil
		}

		if item.Config != nil {
			withThresholds = append(withThresholds, item.Analyzer+"/"+item.Label)
		}
	}

	return dsmsecurity.CheckItem{}, kit.Problemf("Security Advisor has no real-time check %s/%s with thresholds; the checks with thresholds are %s",
		analyzer, label, strings.Join(quoteAll(withThresholds), ", "))
}

// toState shows the thresholds in keys, or every threshold without filter, as
// after an import.
func (r *alertResource) toState(ctx context.Context, analyzer, label string, item dsmsecurity.CheckItem, filter bool, keys []string,
	diags *diag.Diagnostics,
) alertModel {
	shown := map[string]int64{}

	for k, v := range item.Config {
		if !filter || slices.Contains(keys, k) {
			shown[k] = v
		}
	}

	m, d := types.MapValueFrom(ctx, types.Int64Type, shown)
	diags.Append(d...)

	return alertModel{ID: types.StringValue(analyzer + "/" + label), Analyzer: types.StringValue(analyzer), Label: types.StringValue(label), Thresholds: m}
}

func setAlertIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, analyzer, label string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root("analyzer"), types.StringValue(analyzer))...)
	diags.Append(identity.SetAttribute(ctx, path.Root("label"), types.StringValue(label))...)
}

func (r *alertResource) apply(ctx context.Context, config alertModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want, configured := int64Map(ctx, config.Thresholds, diags)
	if diags.HasError() {
		return
	}

	c := r.data.Client
	analyzer, label := config.Analyzer.ValueString(), config.Label.ValueString()

	item, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsecurity.CheckItem]{
		Kind:   "Security Advisor alert thresholds",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, advisorGroup) },
		Read:   func(ctx context.Context) (dsmsecurity.CheckItem, error) { return findCheck(ctx, c, analyzer, label) },
		Write: func(ctx context.Context, cur dsmsecurity.CheckItem) (bool, error) {
			changed := false

			for _, k := range slices.Sorted(maps.Keys(want)) {
				have, ok := cur.Config[k]
				if !ok {
					diags.AddAttributeError(path.Root("thresholds").AtMapKey(k), "No such threshold",
						"The check "+analyzer+"/"+label+" has the thresholds "+strings.Join(quoteAll(slices.Sorted(maps.Keys(cur.Config))), ", ")+".")

					return false, nil
				}

				changed = changed || have != want[k]
			}

			if !changed {
				return false, nil
			}

			// The Control Panel sends every threshold of the check.
			all := maps.Clone(cur.Config)
			maps.Copy(all, want)

			return true, dsmsecurity.SetAlert(ctx, c, analyzer, label, all)
		},
		Shows: func(item dsmsecurity.CheckItem) bool {
			for k, v := range want {
				if have, ok := item.Config[k]; !ok || have != v {
					return false
				}
			}

			return true
		},
	})
	if !ok {
		return
	}

	m := r.toState(ctx, analyzer, label, item, configured, slices.Sorted(maps.Keys(want)), diags)
	diags.Append(state.Set(ctx, &m)...)
	setAlertIdentity(ctx, identity, analyzer, label, diags)
}

func (r *alertResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config alertModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *alertResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior alertModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	analyzer, label := prior.Analyzer.ValueString(), prior.Label.ValueString()

	item, err := findCheck(ctx, r.data.Client, analyzer, label)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Security Advisor alert thresholds", err)
		return
	}

	// After an import every threshold shows; afterwards the ones in state.
	have, ok := int64Map(ctx, prior.Thresholds, &resp.Diagnostics)

	m := r.toState(ctx, analyzer, label, item, ok, slices.Sorted(maps.Keys(have)), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	setAlertIdentity(ctx, resp.Identity, analyzer, label, &resp.Diagnostics)
}

func (r *alertResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config alertModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *alertResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

// ImportState takes `<analyzer>/<label>`, or the identity. Read fills in the
// thresholds; nothing is written.
func (r *alertResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	analyzer, label, ok := strings.Cut(req.ID, "/")

	if req.ID == "" && req.Identity != nil {
		var a, l types.String

		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("analyzer"), &a)...)
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("label"), &l)...)
		if resp.Diagnostics.HasError() {
			return
		}

		analyzer, label, ok = a.ValueString(), l.ValueString(), true
	}

	if !ok || analyzer == "" || label == "" || strings.Contains(label, "/") {
		resp.Diagnostics.AddError("Invalid import ID", "Import a Security Advisor alert with the ID `<analyzer>/<label>`, such as "+
			"`brute_force_attack/BruteForceAttack`; got "+quote(req.ID)+".")

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(analyzer+"/"+label))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("analyzer"), types.StringValue(analyzer))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("label"), types.StringValue(label))...)
	setAlertIdentity(ctx, resp.Identity, analyzer, label, &resp.Diagnostics)
}
