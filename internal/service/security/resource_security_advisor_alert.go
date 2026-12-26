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
	_ resource.ResourceWithConfigure      = (*securityAdvisorAlertResource)(nil)
	_ resource.ResourceWithIdentity       = (*securityAdvisorAlertResource)(nil)
	_ resource.ResourceWithImportState    = (*securityAdvisorAlertResource)(nil)
	_ resource.ResourceWithValidateConfig = (*securityAdvisorAlertResource)(nil)
)

// NewSecurityAdvisorAlertResource returns the
// synology_security_advisor_alert resource.
func NewSecurityAdvisorAlertResource() resource.Resource {
	return &securityAdvisorAlertResource{}
}

type securityAdvisorAlertResource struct {
	data *kit.ProviderData
}

type alertModel struct {
	ID         types.String `tfsdk:"id"`
	Analyzer   types.String `tfsdk:"analyzer"`
	Label      types.String `tfsdk:"label"`
	Thresholds types.Map    `tfsdk:"thresholds"`
}

func (r *securityAdvisorAlertResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_advisor_alert"
}

func (r *securityAdvisorAlertResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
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
				Description: "The check's thresholds by DSM's name, such as `thresh_fails` and `thresh_minutes`; none may be negative. " +
					"Every name must be one the check has. Left unset, it shows every threshold; empty, it manages none.",
				ElementType:   types.Int64Type,
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Map{kit.KeepUnset()},
			},
		},
	}
}

func (r *securityAdvisorAlertResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"analyzer": identityschema.StringAttribute{Description: "The check's analyzer.", RequiredForImport: true},
			"label":    identityschema.StringAttribute{Description: "The check's label.", RequiredForImport: true},
		},
	}
}

func (r *securityAdvisorAlertResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *securityAdvisorAlertResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m alertModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	for _, a := range []struct {
		name string
		v    types.String
	}{{"analyzer", m.Analyzer}, {"label", m.Label}} {
		if kit.Known(a.v) && (a.v.ValueString() == "" || strings.Contains(a.v.ValueString(), "/")) {
			resp.Diagnostics.AddAttributeError(path.Root(a.name), "Invalid "+a.name, a.name+" must be DSM's name for the check, without a slash.")
		}
	}

	checkMapValues(&resp.Diagnostics, "thresholds", m.Thresholds, "a number")

	values := m.Thresholds.Elements()

	for _, k := range slices.Sorted(maps.Keys(values)) {
		if n, ok := values[k].(types.Int64); ok && kit.Known(n) && n.ValueInt64() < 0 {
			resp.Diagnostics.AddAttributeError(path.Root("thresholds").AtMapKey(k), "Invalid threshold", "A threshold must not be negative.")
		}
	}
}

// findCheck reads the check list of the baseline in force and returns the
// check analyzer/label with its thresholds.
func findCheck(ctx context.Context, c *client.Client, analyzer, label string) (dsmsecurity.CheckItem, error) {
	items, err := dsmsecurity.CurrentChecklist(ctx, c)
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

// alertState is item as state, with the thresholds in managed, or every one
// when managed is nil.
func alertState(ctx context.Context, item dsmsecurity.CheckItem, managed map[string]int64, diags *diag.Diagnostics) alertModel {
	return alertModel{
		ID:         types.StringValue(item.Analyzer + "/" + item.Label),
		Analyzer:   types.StringValue(item.Analyzer),
		Label:      types.StringValue(item.Label),
		Thresholds: managedMap(ctx, types.Int64Type, item.Config, managed, diags),
	}
}

func setAlertIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, analyzer, label string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root("analyzer"), types.StringValue(analyzer))...)
	diags.Append(identity.SetAttribute(ctx, path.Root("label"), types.StringValue(label))...)
}

func (r *securityAdvisorAlertResource) apply(ctx context.Context, config alertModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want := mapValues[int64](ctx, config.Thresholds, diags)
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
		Check: func(_ context.Context, current dsmsecurity.CheckItem, diags *diag.Diagnostics) {
			has := slices.Sorted(maps.Keys(current.Config))

			for _, k := range slices.Sorted(maps.Keys(want)) {
				if _, ok := current.Config[k]; !ok {
					diags.AddAttributeError(path.Root("thresholds").AtMapKey(k), "No such threshold",
						"The check "+analyzer+"/"+label+" has the thresholds "+strings.Join(quoteAll(has), ", ")+".")
				}
			}
		},
		Write: func(ctx context.Context, current dsmsecurity.CheckItem) (bool, error) {
			if mapShows(current.Config, want) {
				return false, nil
			}

			// The Control Panel sends every threshold of the check.
			all := maps.Clone(current.Config)
			maps.Copy(all, want)

			return true, dsmsecurity.SetAlert(ctx, c, analyzer, label, all)
		},
		Shows: func(item dsmsecurity.CheckItem) bool { return mapShows(item.Config, want) },
	})
	if !ok {
		return
	}

	m := alertState(ctx, item, want, diags)
	diags.Append(state.Set(ctx, &m)...)
	setAlertIdentity(ctx, identity, analyzer, label, diags)
}

func (r *securityAdvisorAlertResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config alertModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityAdvisorAlertResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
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
	m := alertState(ctx, item, mapValues[int64](ctx, prior.Thresholds, &resp.Diagnostics), &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	setAlertIdentity(ctx, resp.Identity, analyzer, label, &resp.Diagnostics)
}

func (r *securityAdvisorAlertResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config alertModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *securityAdvisorAlertResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

// ImportState takes `<analyzer>/<label>`, or the identity. Read fills in the
// thresholds; nothing is written.
func (r *securityAdvisorAlertResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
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
