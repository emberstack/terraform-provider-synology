package appportal

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*appPortalAccessControlProfileResource)(nil)
	_ resource.ResourceWithImportState    = (*appPortalAccessControlProfileResource)(nil)
	_ resource.ResourceWithIdentity       = (*appPortalAccessControlProfileResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*appPortalAccessControlProfileResource)(nil)
	_ resource.ResourceWithValidateConfig = (*appPortalAccessControlProfileResource)(nil)
)

// NewAppPortalAccessControlProfileResource returns the
// synology_appportal_access_control_profile resource.
func NewAppPortalAccessControlProfileResource() resource.Resource {
	return &appPortalAccessControlProfileResource{}
}

type appPortalAccessControlProfileResource struct {
	data *kit.ProviderData
}

type accessControlProfileModel struct {
	ID    types.String `tfsdk:"id"`
	Name  types.String `tfsdk:"name"`
	Rules types.List   `tfsdk:"rules"`
}

type accessRuleModel struct {
	Address types.String `tfsdk:"address"`
	Allow   types.Bool   `tfsdk:"allow"`
}

func (r *appPortalAccessControlProfileResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_access_control_profile"
}

func (r *appPortalAccessControlProfileResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "An access control profile of DSM's Login Portal (Control Panel > Login Portal > Advanced > Access Control " +
			"Profile): an ordered list of addresses to allow or deny, which reverse proxy rules refer to. DSM applies the rules top to " +
			"bottom; a client no rule matches is allowed. A name another profile has is refused (import that profile instead), so " +
			"handing a name from one managed profile to another takes two applies. DSM deletes a profile that is still used and " +
			"leaves its users without access control, so the provider refuses to delete a profile a reverse proxy rule or an " +
			"application uses, and names them.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's UUID for the profile.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Profile name, unique among profiles.",
				Required:    true,
				Validators:  []validator.String{kit.NotEmpty{}},
			},
			"rules": schema.ListNestedAttribute{
				Description: "Rules, applied in order.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"address": schema.StringAttribute{
							Description: "An IP address or CIDR prefix, IPv4 or IPv6, such as `192.0.2.0/24`; null matches every address.",
							Optional:    true,
						},
						"allow": schema.BoolAttribute{Description: "Whether matching clients are allowed; false denies them.", Required: true},
					},
				},
			},
		},
	}
}

func (r *appPortalAccessControlProfileResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's UUID for the profile.", RequiredForImport: true},
		},
	}
}

func (r *appPortalAccessControlProfileResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *appPortalAccessControlProfileResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config accessControlProfileModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rules, _ := objectsOf[accessRuleModel](ctx, config.Rules, &resp.Diagnostics)

	for i, rule := range rules {
		if kit.Known(rule.Address) {
			if why := checkAddress(rule.Address.ValueString()); why != "" {
				resp.Diagnostics.AddAttributeError(path.Root("rules").AtListIndex(i).AtName("address"), "Invalid address",
					fmt.Sprintf("%q %s; use null for every address.", rule.Address.ValueString(), why))
			}
		}
	}
}

func (r *appPortalAccessControlProfileResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.data == nil {
		return
	}

	var plan accessControlProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	// A new profile's name is checked when it is created: at plan time an
	// object this apply replaces still holds it.
	if resp.Diagnostics.HasError() || !kit.Known(plan.Name) || req.State.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	r.checkName(ctx, r.data.Client, plan.Name.ValueString(), plan.ID.ValueString(), &resp.Diagnostics)
}

// checkName reports another profile named name.
func (r *appPortalAccessControlProfileResource) checkName(ctx context.Context, c *client.Client, name, self string, diags *diag.Diagnostics) {
	profiles, err := dsmappportal.Profiles(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM access control profiles", err)
		return
	}

	for _, p := range profiles {
		if p.Name == name && p.UUID != self {
			diags.AddAttributeError(path.Root("name"), "Access control profile already exists",
				fmt.Sprintf("DSM already has an access control profile named %q (id %s). Import it with an import block instead.", name, p.UUID))
		}
	}
}

// refuseProfileInUse reports the rules and applications that use the profile
// id. DSM deletes it all the same: they keep its id, and then every client may
// use them.
func refuseProfileInUse(ctx context.Context, c *client.Client, id, name string, diags *diag.Diagnostics) {
	rules, err := dsmappportal.Rules(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM reverse proxy rules", err)
		return
	}

	var users []string

	for _, rule := range rules {
		if rule.ProfileID != nil && *rule.ProfileID == id {
			users = append(users, fmt.Sprintf("reverse proxy rule %q", rule.Description))
		}
	}

	apps, err := dsmappportal.Applications(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM applications", err)
		return
	}

	for _, a := range apps {
		if a.ProfileID != nil && *a.ProfileID == id {
			users = append(users, fmt.Sprintf("application %q", a.DisplayName))
		}
	}

	if len(users) > 0 {
		diags.AddError("Access control profile is in use",
			fmt.Sprintf("Access control profile %q is used by %s. DSM would delete it and leave them without access control; change them first.",
				name, strings.Join(users, ", ")))
	}
}

func profileFrom(ctx context.Context, m accessControlProfileModel, diags *diag.Diagnostics) dsmappportal.Profile {
	p := dsmappportal.Profile{UUID: m.ID.ValueString(), Name: m.Name.ValueString(), Rules: []dsmappportal.AccessRule{}}

	rules, _ := objectsOf[accessRuleModel](ctx, m.Rules, diags)
	for _, rule := range rules {
		p.Rules = append(p.Rules, dsmappportal.AccessRule{Address: rule.Address.ValueString(), Allow: rule.Allow.ValueBool()})
	}

	return p
}

func sameProfile(got, want dsmappportal.Profile) bool {
	if got.Name != want.Name || len(got.Rules) != len(want.Rules) {
		return false
	}

	for i := range got.Rules {
		if got.Rules[i] != want.Rules[i] {
			return false
		}
	}

	return true
}

func findProfileByName(ctx context.Context, c *client.Client, name string) (dsmappportal.Profile, bool, error) {
	profiles, err := dsmappportal.Profiles(ctx, c)
	if err != nil {
		return dsmappportal.Profile{}, false, err
	}

	for _, p := range profiles {
		if p.Name == name {
			return p, true, nil
		}
	}

	return dsmappportal.Profile{}, false, nil
}

func (r *appPortalAccessControlProfileResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan accessControlProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	want := profileFrom(ctx, plan, &resp.Diagnostics)

	r.checkName(ctx, c, want.Name, "", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := dsmappportal.CreateProfile(ctx, c, want); err != nil {
		if client.OutcomeUnknown(err) {
			if p, found, readErr := findProfileByName(ctx, c, want.Name); readErr == nil && found {
				r.save(ctx, &resp.State, resp.Identity, p, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, profileKind, want.Name, false)
			}
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM access control profile", err)

		return
	}

	var created dsmappportal.Profile

	found, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		p, found, err := findProfileByName(ctx, c, want.Name)
		created = p

		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, profileKind, want.Name, err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("DSM accepted the create, but the access control profile did not appear",
			fmt.Sprintf("No profile named %q appeared. Check Control Panel > Login Portal > Advanced > Access Control Profile.", want.Name))
		return
	}

	r.save(ctx, &resp.State, resp.Identity, created, &resp.Diagnostics)

	if !sameProfile(created, want) {
		kit.NotStored(&resp.Diagnostics, profileKind, "rules", false)
	}
}

func (r *appPortalAccessControlProfileResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state accessControlProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	p, found, err := dsmappportal.FindProfile(ctx, c, id)
	if err == nil && !found {
		// The list carries no total; read once more before forgetting.
		p, found, err = dsmappportal.FindProfile(ctx, c, id)
	}

	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM access control profile", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	r.save(ctx, &resp.State, resp.Identity, p, &resp.Diagnostics)
}

func (r *appPortalAccessControlProfileResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state accessControlProfileModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	id := state.ID.ValueString()
	plan.ID = state.ID
	want := profileFrom(ctx, plan, &resp.Diagnostics)

	r.checkName(ctx, c, want.Name, id, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	current, found, err := dsmappportal.FindProfile(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM access control profile before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Access control profile is missing on DSM",
			fmt.Sprintf("DSM no longer lists access control profile %s. Refresh to see what Terraform plans next.", id))
		return
	}

	// The rules are authoritative: a change made in DSM after the plan would
	// be overwritten without the plan showing it.
	if prior := profileFrom(ctx, state, &resp.Diagnostics); !sameProfile(current, prior) {
		resp.Diagnostics.AddError("Access control profile changed after the plan",
			fmt.Sprintf("Access control profile %s differs in DSM from what the plan was made against. Run terraform plan again and "+
				"review the changes.", id))
		return
	}

	last := current

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM access control profile",
		Err:     dsmappportal.UpdateProfile(ctx, c, want),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			p, found, err := dsmappportal.FindProfile(ctx, c, id)
			if err != nil || !found {
				return false, err
			}

			last = p

			return sameProfile(p, want), nil
		},
		NotStored: fmt.Sprintf("Access control profile %s reads back differently from the configuration.", id),
	})

	r.save(ctx, &resp.State, resp.Identity, last, &resp.Diagnostics)
}

func (r *appPortalAccessControlProfileResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state accessControlProfileModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	if _, found, err := dsmappportal.FindProfile(ctx, c, id); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM access control profile before delete", err)
		return
	} else if !found {
		return
	}

	// Checked here, not in the plan: a rule the same run destroys or changes
	// stops using the profile first.
	if refuseProfileInUse(ctx, c, id, state.Name.ValueString(), &resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM access control profile",
		Err:     dsmappportal.DeleteProfile(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmappportal.FindProfile(ctx, c, id)
			return !found, err
		},
		NotStored: fmt.Sprintf("Access control profile %s is still listed.", id),
	})
}

func (r *appPortalAccessControlProfileResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("id"), req, resp)
}

func profileRulesValue(p dsmappportal.Profile, diags *diag.Diagnostics) types.List {
	items := make([]attr.Value, 0, len(p.Rules))

	for _, rule := range p.Rules {
		address := types.StringNull()
		if rule.Address != "" {
			address = types.StringValue(rule.Address)
		}

		v, d := types.ObjectValue(accessTypes, map[string]attr.Value{"address": address, "allow": types.BoolValue(rule.Allow)})
		diags.Append(d...)
		items = append(items, v)
	}

	list, d := types.ListValue(types.ObjectType{AttrTypes: accessTypes}, items)
	diags.Append(d...)

	return list
}

func (r *appPortalAccessControlProfileResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, p dsmappportal.Profile, diags *diag.Diagnostics) {
	m := accessControlProfileModel{ID: types.StringValue(p.UUID), Name: types.StringValue(p.Name), Rules: profileRulesValue(p, diags)}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, uuidIdentityModel{ID: types.StringValue(p.UUID)})...)
	}
}
