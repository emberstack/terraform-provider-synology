package surveillancestation

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// licenseLock is the dsm.Serialize key every licence write holds, from the
// list before it to the read that confirms it: Surveillance Station's answer
// to an add names no licence, so the licence is the one with the key, and
// Terraform writes resources in parallel.
const licenseLock = "surveillancestation-license"

// licenseKeyPattern is a key as Surveillance Station lists it: its page
// strips everything but letters and digits, and sends capitals.
var licenseKeyPattern = regexp.MustCompile(`^[A-Z0-9]+$`)

var (
	_ resource.ResourceWithConfigure      = (*surveillanceStationLicenseResource)(nil)
	_ resource.ResourceWithImportState    = (*surveillanceStationLicenseResource)(nil)
	_ resource.ResourceWithIdentity       = (*surveillanceStationLicenseResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*surveillanceStationLicenseResource)(nil)
	_ resource.ResourceWithValidateConfig = (*surveillanceStationLicenseResource)(nil)
)

// NewSurveillanceStationLicenseResource returns the
// synology_surveillancestation_license resource.
func NewSurveillanceStationLicenseResource() resource.Resource {
	return &surveillanceStationLicenseResource{}
}

type surveillanceStationLicenseResource struct {
	data *kit.ProviderData
}

type surveillanceStationLicenseResourceModel struct {
	ID                 types.Int64  `tfsdk:"id"`
	Key                types.String `tfsdk:"key"`
	Quota              types.Int64  `tfsdk:"quota"`
	InstalledAt        types.String `tfsdk:"installed_at"`
	ExpiresAt          types.String `tfsdk:"expires_at"`
	Expired            types.Bool   `tfsdk:"expired"`
	DeletionProtection types.Bool   `tfsdk:"deletion_protection"`
}

type surveillanceStationLicenseIdentityModel struct {
	ID types.Int64 `tfsdk:"id"`
}

func (r *surveillanceStationLicenseResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_surveillancestation_license"
}

func (r *surveillanceStationLicenseResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A camera licence key of Surveillance Station (Licence). Adding it has Surveillance Station activate the key with " +
			"Synology's activation server, which binds it to this NAS; destroying it deletes the licence, which gives the key back there, " +
			"so that another NAS can add it. Both need Surveillance Station to reach the activation server. Surveillance Station's page " +
			"warns that a delete it cannot report there leaves the key bound to this NAS; what Surveillance Station does then has not " +
			"been seen. A key Surveillance Station already holds is refused: import it instead. The licences the model comes with are " +
			"not a key and are not managed. The resource is bound to Surveillance Station's id of the licence: one deleted there is " +
			"added again. A destroy, and a change of `key`, which replaces the licence, are refused while `deletion_protection` is on.",
		Attributes: map[string]schema.Attribute{
			"id": schema.Int64Attribute{
				Description:   "Surveillance Station's id of the licence, which binds the resource to it.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"key": schema.StringAttribute{
				Description: "The licence key, as Surveillance Station lists it: its capitals and digits, without dashes or spaces, " +
					"such as `upper(replace(var.key, \"-\", \"\"))` of a key written in groups. Sensitive, and stored in state: " +
					"Surveillance Station returns it to any administrator. Changing it replaces the licence. While " +
					"`deletion_protection` is on, a key that is not known until apply plans no replace: the apply keeps the licence " +
					"when the key turns out the same, and refuses a new one.",
				Required:  true,
				Sensitive: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplaceIf(licenseKeyReplaces, licenseKeyReplacesDescription, licenseKeyReplacesDescription),
				},
			},
			"quota": schema.Int64Attribute{
				Description:   "How many cameras the licence allows.",
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.UseStateForUnknown()},
			},
			"installed_at": schema.StringAttribute{
				Description:   "When the licence was added, in RFC 3339 UTC.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expires_at": schema.StringAttribute{
				Description:   "When the licence expires, in RFC 3339 UTC; null for a licence that does not expire.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expired": schema.BoolAttribute{
				Description:   "Whether Surveillance Station reports the licence as expired.",
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to destroy the licence, and to replace it for a new `key`. Defaults to true; " +
					"an imported licence is protected.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
		},
	}
}

func (r *surveillanceStationLicenseResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest,
	resp *resource.IdentitySchemaResponse,
) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.Int64Attribute{
				Description:       "Surveillance Station's id of the licence.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *surveillanceStationLicenseResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *surveillanceStationLicenseResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest,
	resp *resource.ValidateConfigResponse,
) {
	var config surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Key; kit.Known(v) && !licenseKeyPattern.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("key"), "Invalid licence key",
			"A licence key is written as Surveillance Station lists it: capital letters and digits only, without dashes or spaces. "+
				"For a key written in groups, such as on its card, use upper(replace(var.key, \"-\", \"\")).")
	}
}

func (r *surveillanceStationLicenseResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !licenseProtected(state) {
		return
	}

	if req.Plan.Raw.IsNull() {
		resp.Diagnostics.AddError("Deletion protection is on", licenseProtectionDetail(state.ID.ValueInt64(), "destroy"))
		return
	}

	var plan surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if kit.Known(plan.Key) && plan.Key.ValueString() != state.Key.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("key"), "Deletion protection is on",
			licenseProtectionDetail(state.ID.ValueInt64(), "replace for a new key"))
	}
}

func licenseProtected(state surveillanceStationLicenseResourceModel) bool {
	return state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool()
}

const licenseKeyReplacesDescription = "A changed key replaces the licence. While deletion_protection is on, a key that is not known " +
	"until apply plans no replace."

// licenseKeyReplaces decides whether a key that differs from state replaces
// the licence. A key that is not known until apply counts as changed, as the
// framework's RequiresReplace has it, and a replace gives the key back to the
// activation server and activates it again, also when it turns out the same.
// A protected licence therefore plans no replace for one: the apply plans
// again with the key known, where ModifyPlan refuses another key and the same
// one changes nothing.
func licenseKeyReplaces(ctx context.Context, req planmodifier.StringRequest, resp *stringplanmodifier.RequiresReplaceIfFuncResponse) {
	resp.RequiresReplace = true

	if !req.PlanValue.IsUnknown() {
		return
	}

	var protection types.Bool

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("deletion_protection"), &protection)...)

	// Null, which an import leaves until the next read, protects too.
	if protection.IsNull() || protection.ValueBool() {
		resp.RequiresReplace = false
	}
}

// licenseProtectionDetail explains a refused destroy of the licence id. It
// names the licence by id: the key is sensitive.
func licenseProtectionDetail(id int64, what string) string {
	return fmt.Sprintf("The Surveillance Station licence with id %d has deletion_protection = true, so Terraform does not %s it. "+
		"Set deletion_protection to false and apply first, or remove the resource from Terraform with a removed block "+
		"(lifecycle { destroy = false }) to stop managing the licence without deleting it.", id, what)
}

func (r *surveillanceStationLicenseResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	key := plan.Key.ValueString()

	defer dsm.Serialize(c, licenseLock)()

	before, err := dsmsurveillancestation.ListLicenses(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station licences before adding one", err)
		return
	}

	if l, found := dsmsurveillancestation.LicenseWithKey(before, key); found {
		resp.Diagnostics.AddAttributeError(path.Root("key"), "Licence key already added",
			fmt.Sprintf("Surveillance Station already holds this licence key, as the licence with id %d. The provider never adopts an "+
				"existing licence; import it with an import block (id = %q) instead.", l.ID, strconv.FormatInt(l.ID, 10)))

		return
	}

	addErr := dsmsurveillancestation.AddLicense(ctx, c, key)
	if addErr != nil && !client.OutcomeUnknown(addErr) {
		kit.AddError(&resp.Diagnostics, "Adding Surveillance Station licence", addErr)
		return
	}

	// After a lost reply too, the key decides: it was not there before, and
	// no other licence write ran since.
	var added *dsmsurveillancestation.License

	_, err = kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		all, err := dsmsurveillancestation.ListLicenses(ctx, c)
		if l, found := dsmsurveillancestation.LicenseWithKey(all, key); err == nil && found {
			added = &l
		}

		return added != nil, err
	})

	switch {
	case added == nil && addErr != nil:
		kit.AddError(&resp.Diagnostics, "Adding Surveillance Station licence", addErr)
		resp.Diagnostics.AddError("Surveillance Station licence may have been added",
			"Surveillance Station did not confirm the add, and does not list the key now. Check Licence in Surveillance Station: "+
				"if it lists the key, import the licence; otherwise apply again.")

		return
	case added == nil && err != nil:
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station licences after adding one", err)
		return
	case added == nil:
		resp.Diagnostics.AddError("Surveillance Station accepted the licence, but does not list it",
			"Surveillance Station answered the add of the licence key, but does not list the key. Check Licence in Surveillance Station.")

		return
	}

	if !r.setState(ctx, &resp.State, resp.Identity, *added, plan, &resp.Diagnostics) {
		resp.Diagnostics.AddError("Surveillance Station licence added, but not saved to state",
			fmt.Sprintf("Surveillance Station added the licence with id %d, but it could not be saved to state. Import it with an "+
				"import block (id = %q).", added.ID, strconv.FormatInt(added.ID, 10)))
	}
}

func (r *surveillanceStationLicenseResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueInt64()

	l, found, err := dsmsurveillancestation.FindLicense(ctx, r.data.Client, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station licence", err)
		return
	}

	// An id that now holds another key is another licence: this one is gone.
	// An import has no key yet.
	if !found || (kit.Known(state.Key) && !strings.EqualFold(l.Key, state.Key.ValueString())) {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, surveillanceStationLicenseIdentityModel{ID: state.ID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if l.Default() {
		resp.Diagnostics.AddError("Not a licence key",
			fmt.Sprintf("The licence with id %d holds the licences the model comes with, which have no key; this resource manages "+
				"licence keys only.", id))

		return
	}

	// Import leaves deletion_protection null; an imported licence is
	// protected.
	if !kit.Known(state.DeletionProtection) {
		state.DeletionProtection = types.BoolValue(true)
	}

	r.setState(ctx, &resp.State, resp.Identity, l, state, &resp.Diagnostics)
}

func (r *surveillanceStationLicenseResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only deletion_protection changes in place, and Surveillance Station
	// does not hold it: the licence is read to refresh the rest.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	id := state.ID.ValueInt64()

	l, found, err := dsmsurveillancestation.FindLicense(ctx, r.data.Client, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station licence", err)
		return
	}

	if !found || !strings.EqualFold(l.Key, state.Key.ValueString()) {
		resp.Diagnostics.AddError("Licence was deleted outside Terraform",
			fmt.Sprintf("Surveillance Station has no licence with id %d and this key any more. Refresh, and Terraform plans to add it "+
				"again.", id))

		return
	}

	r.setState(ctx, &resp.State, resp.Identity, l, plan, &resp.Diagnostics)
}

func (r *surveillanceStationLicenseResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state surveillanceStationLicenseResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueInt64()

	// ModifyPlan refuses a destroy and a new key, but not the delete of a
	// replace Terraform was told to make (a tainted licence, -replace): that
	// one stops here, before anything is sent.
	if licenseProtected(state) {
		resp.Diagnostics.AddError("Deletion protection is on", licenseProtectionDetail(id, "destroy"))
		return
	}

	defer dsm.Serialize(c, licenseLock)()

	current, found, err := dsmsurveillancestation.FindLicense(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading Surveillance Station licence before delete", err)
		return
	}

	// An id that holds another key is not this licence, which is gone.
	if !found || !strings.EqualFold(current.Key, state.Key.ValueString()) {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting Surveillance Station licence",
		Err:     dsmsurveillancestation.DeleteLicense(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmsurveillancestation.FindLicense(ctx, c, id)
			return !found, err
		},
		NotStored: fmt.Sprintf("The licence with id %d is still there.", id),
	})
}

func (r *surveillanceStationLicenseResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if req.ID == "" {
		var identity surveillanceStationLicenseIdentityModel
		if resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...); resp.Diagnostics.HasError() {
			return
		}

		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), identity.ID)...)

		return
	}

	id, err := strconv.ParseInt(req.ID, 10, 64)
	if err != nil || id < 0 {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("The import ID of a licence is Surveillance Station's id of the licence, a number such as 1, not %q.", req.ID))

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
}

// setState writes an observed licence to state and identity, and reports
// whether it did. prior gives what Surveillance Station does not hold:
// deletion_protection.
func (r *surveillanceStationLicenseResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity,
	l dsmsurveillancestation.License, prior surveillanceStationLicenseResourceModel, diags *diag.Diagnostics,
) bool {
	var own diag.Diagnostics
	defer func() { diags.Append(own...) }()

	own.Append(state.Set(ctx, surveillanceStationLicenseResourceModel{
		ID:                 types.Int64Value(l.ID),
		Key:                types.StringValue(l.Key),
		Quota:              types.Int64Value(l.Quota),
		InstalledAt:        kit.EpochTime(l.InstalledAt),
		ExpiresAt:          kit.EpochTime(l.ExpiresAt),
		Expired:            types.BoolValue(l.Expired),
		DeletionProtection: prior.DeletionProtection,
	})...)

	if identity != nil {
		own.Append(identity.Set(ctx, surveillanceStationLicenseIdentityModel{ID: types.Int64Value(l.ID)})...)
	}

	return !own.HasError()
}
