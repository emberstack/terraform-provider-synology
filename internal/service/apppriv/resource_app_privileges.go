// Package apppriv holds synology_app_privileges: which local users and
// groups may use an application, and whether everyone else may.
package apppriv

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithImportState    = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithIdentity       = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*appPrivilegesResource)(nil)
)

// NewAppPrivilegesResource returns the synology_app_privileges resource.
func NewAppPrivilegesResource() resource.Resource {
	return &appPrivilegesResource{}
}

type appPrivilegesResource struct {
	data *kit.ProviderData
}

type appPrivilegesResourceModel struct {
	ID       types.String `tfsdk:"id"`
	AppID    types.String `tfsdk:"app_id"`
	Users    types.Map    `tfsdk:"users"`
	Groups   types.Map    `tfsdk:"groups"`
	Everyone types.Object `tfsdk:"everyone"`
	UserIDs  types.Map    `tfsdk:"user_ids"`
	GroupIDs types.Map    `tfsdk:"group_ids"`
}

// typedMap is one of a model's maps by principal name, with the principals'
// type.
type typedMap struct {
	typ    string
	values types.Map
}

// ruleMaps returns the model's rules of users and groups, always in the same
// order, so that diagnostics are too.
func (m appPrivilegesResourceModel) ruleMaps() []typedMap {
	return []typedMap{{dsmapppriv.TypeUser, m.Users}, {dsmapppriv.TypeGroup, m.Groups}}
}

// idMaps returns the model's principal IDs, in the order of ruleMaps.
func (m appPrivilegesResourceModel) idMaps() []typedMap {
	return []typedMap{{dsmapppriv.TypeUser, m.UserIDs}, {dsmapppriv.TypeGroup, m.GroupIDs}}
}

type ruleModel struct {
	Access   types.String `tfsdk:"access"`
	AllowIPs types.Set    `tfsdk:"allow_ips"`
	DenyIPs  types.Set    `tfsdk:"deny_ips"`
}

type appPrivilegesIdentityModel struct {
	AppID types.String `tfsdk:"app_id"`
}

var ruleType = types.ObjectType{AttrTypes: map[string]attr.Type{
	"access":    types.StringType,
	"allow_ips": types.SetType{ElemType: types.StringType},
	"deny_ips":  types.SetType{ElemType: types.StringType},
}}

func (r *appPrivilegesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_app_privileges"
}

func ruleMap(kind string) schema.MapNestedAttribute {
	return schema.MapNestedAttribute{
		Description: "Rules for local " + kind + "s, keyed by " + kind + " name; every one must exist. A local " + kind +
			" not listed gets no rule of its own and inherits the default privilege and its groups' rules. Defaults to none.",
		Optional:     true,
		Computed:     true,
		Default:      mapdefault.StaticValue(types.MapValueMust(ruleType, map[string]attr.Value{})),
		NestedObject: schema.NestedAttributeObject{Attributes: ruleAttributes()},
	}
}

// ruleAttributes are the attributes of one rule, whoever it is for.
func ruleAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"access": schema.StringAttribute{
			Description: "`allow` or `deny` from every address, or `custom` for the addresses in `allow_ips` and `deny_ips`. " +
				"Deny wins over allow.",
			Required: true,
		},
		"allow_ips": schema.SetAttribute{
			Description: "With `custom`: the addresses allowed, each an IPv4 address, an IPv4 network as " +
				"`address/dotted-mask` (`192.0.2.0/255.255.255.0`) or `address/prefix`, an IPv6 address or an IPv6 network as `address/prefix`. " +
				"IPv6 is written as DSM stores it: lower case and shortened (`2001:db8::1`), and an IPv4-mapped address as IPv4.",
			ElementType: types.StringType,
			Optional:    true,
		},
		"deny_ips": schema.SetAttribute{
			Description: "With `custom`: the addresses denied, in the forms `allow_ips` takes.",
			ElementType: types.StringType,
			Optional:    true,
		},
	}
}

func (r *appPrivilegesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The rules of one application for local users and groups (Control Panel > Application Privileges). It is " +
			"authoritative for local users and groups: a rule of one the configuration does not list is removed. The default " +
			"privilege is changed only when `everyone` is set, and rules of directory accounts are neither shown nor changed. " +
			"Creating refuses to remove or change a rule a user or group already has; import the resource to take the rules " +
			"over. Destroying the resource leaves the rules in DSM as they are, the default privilege included. DSM drops the " +
			"rules of a deleted user or group, so the rules are bound to the IDs of the users and groups they name " +
			"(`user_ids`, `group_ids`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The application's ID.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"app_id": schema.StringAttribute{
				Description: "The application's ID, such as `SYNO.FTP` or `SYNO.SDS.App.FileStation3.Instance`. One DSM lists " +
					"must be offered to local accounts; one it does not list, such as that of a package that is not installed, is " +
					"taken as written, and DSM keeps its rules. `SYNO.Desktop` is DSM itself: a rule there decides who may sign in. " +
					"Changing it forgets the old application's rules, leaving them in DSM.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"users":  ruleMap("user"),
			"groups": ruleMap("group"),
			"everyone": schema.SingleNestedAttribute{
				Description: "The application's default privilege: the rule DSM keeps for everyone, next to those of users and groups. " +
					"Unset, it is not managed: it shows what DSM has, null when DSM has none, and is never changed. Set, creating the " +
					"resource replaces the rule DSM has instead of refusing. It cannot be deleted: removing it from the configuration " +
					"leaves the rule in DSM as it is.",
				Attributes:    ruleAttributes(),
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Object{kit.KeepUnset()},
			},
			"user_ids":  idMap("user", "uid"),
			"group_ids": idMap("group", "gid"),
		},
	}
}

func idMap(kind, idName string) schema.MapAttribute {
	return schema.MapAttribute{
		Description: "The " + idName + " of each " + kind + " with a rule, keyed by name. When DSM lists one of them with another " +
			idName + ", it was deleted and created again outside Terraform, and DSM dropped its rules: the resource leaves state " +
			"with a warning, and the next plan shows creating the rules again, which refuses to take over rules DSM has. An " +
			"apply whose plan was made before the change is refused.",
		ElementType: types.Int64Type,
		Computed:    true,
	}
}

func (r *appPrivilegesResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"app_id": identityschema.StringAttribute{Description: "The application's ID.", RequiredForImport: true},
		},
	}
}

func (r *appPrivilegesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// ModifyPlan keeps the principals' IDs while the plan names the same
// principals.
func (r *appPrivilegesResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The IDs change only with the principals the rules name. State written
	// before the IDs existed holds none (until a refresh binds them), and
	// every apply writes a map, so a null one stays unknown in the plan.
	if sameKeys(plan.Users, state.Users) && kit.Known(state.UserIDs) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("user_ids"), state.UserIDs)...)
	}

	if sameKeys(plan.Groups, state.Groups) && kit.Known(state.GroupIDs) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("group_ids"), state.GroupIDs)...)
	}
}

// sameKeys reports whether two known maps have the same keys.
func sameKeys(a, b types.Map) bool {
	if a.IsUnknown() || b.IsUnknown() || len(a.Elements()) != len(b.Elements()) {
		return false
	}

	for k := range a.Elements() {
		if _, ok := b.Elements()[k]; !ok {
			return false
		}
	}

	return true
}

func (r *appPrivilegesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	want := policyFromModel(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	app := plan.AppID.ValueString()
	c := r.data.Client
	defer dsmapppriv.LockApp(c, app)()

	ids, ok := prepare(ctx, c, app, want, &resp.Diagnostics)
	if !ok {
		return
	}

	have, err := readPolicy(ctx, c, app)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM application privileges before create", err)
		return
	}

	// Never adopt: a plan for a new resource cannot show what it would
	// remove or change. The everyone rule is a setting DSM gives its
	// applications, not an object somebody made.
	var conflicting []string
	for _, k := range sortedKeys(have.withoutEveryone()) {
		if w, ok := want[k]; !ok || !sameRule(w, have[k]) {
			conflicting = append(conflicting, fmt.Sprintf("%s %q", k.typ, k.name))
		}
	}

	if len(conflicting) > 0 {
		resp.Diagnostics.AddError("The application already has rules",
			fmt.Sprintf("%s has rules for %s that this configuration would remove or change. Creating the resource would change them "+
				"unseen; import it with an import block to see them in the plan.", app, strings.Join(conflicting, ", ")))
		return
	}

	last := r.write(ctx, app, have, want, &resp.Diagnostics)
	if _, managed := want[everyoneKey]; !managed {
		last = last.withEveryoneOf(have)
	}

	setPolicyState(ctx, &resp.State, resp.Identity, app, last, ids, &resp.Diagnostics)
}

// prepare checks a write of want to an application against DSM: that DSM
// offers the application to local accounts, that every principal exists, and that the
// application takes the rules' addresses. It returns the IDs of DSM's users and
// groups.
func prepare(ctx context.Context, c *client.Client, app string, want policy, diags *diag.Diagnostics) (principals, bool) {
	a, ok := findApp(ctx, c, app, diags)
	if !ok {
		return nil, false
	}

	ids, err := readPrincipals(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM users and groups", err)
		return nil, false
	}

	refused := checkRules(a, ids, want)
	diags.Append(refused...)

	return ids, !refused.HasError()
}

// findApp returns the application as DSM lists it, and refuses one DSM lists
// for other accounts than local ones only. DSM stores and lists the rules of an
// application it does not list, such as one whose package is not installed.
func findApp(ctx context.Context, c *client.Client, app string, diags *diag.Diagnostics) (dsmapppriv.App, bool) {
	apps, err := dsmapppriv.Apps(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM applications", err)
		return dsmapppriv.App{}, false
	}

	i := slices.IndexFunc(apps, func(a dsmapppriv.App) bool { return a.ID == app })
	if i < 0 {
		return dsmapppriv.App{ID: app, Local: true, SupportIP: true}, true
	}

	if !apps[i].Local {
		diags.AddAttributeError(path.Root("app_id"), "Application not for local accounts",
			fmt.Sprintf("DSM does not offer the privileges of %q to local accounts (Control Panel > Application Privileges).", app))
		return dsmapppriv.App{}, false
	}

	return apps[i], true
}

// checkRules refuses rules for users and groups DSM does not have, and address
// rules for an application that takes none.
func checkRules(app dsmapppriv.App, ids principals, want policy) diag.Diagnostics {
	var diags diag.Diagnostics

	for _, k := range sortedKeys(want) {
		if _, found := ids[k]; !found && k != everyoneKey {
			diags.AddAttributeError(k.path(), "No such "+k.typ, fmt.Sprintf("DSM has no local %s named exactly %q.", k.typ, k.name))
		}

		if want[k].Access() == dsmapppriv.AccessCustom && !app.SupportIP {
			diags.AddAttributeError(k.path(), "Custom access is not offered", fmt.Sprintf("%s takes no address rules; use allow or deny.", app.ID))
		}
	}

	return diags
}

func (r *appPrivilegesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state appPrivilegesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	app := state.AppID.ValueString()
	c := r.data.Client

	have, err := readPolicy(ctx, c, app)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM application privileges", err)
		return
	}

	ids, err := readPrincipals(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM users and groups", err)
		return
	}

	if gone := replacedPrincipals(boundIDs(ctx, state, &resp.Diagnostics), ids); len(gone) > 0 {
		resp.Diagnostics.AddWarning("User or group was replaced outside Terraform",
			fmt.Sprintf("DSM lists %s under another ID: deleted and created again, and DSM dropped the old one's rules. The rules of %s "+
				"are forgotten, and the next plan shows creating them again, which refuses to take over rules DSM has.", strings.Join(gone, ", "), app))

		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, appPrivilegesIdentityModel{AppID: state.AppID})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	setPolicyState(ctx, &resp.State, resp.Identity, app, have, ids, &resp.Diagnostics)
}

func (r *appPrivilegesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	// The plan holds state's everyone rule when the configuration has none.
	var everyone types.Object
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, everyoneKey.path(), &everyone)...)

	want := policyFromModel(ctx, plan, &resp.Diagnostics)
	prior := policyFromModel(ctx, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	managed := !everyone.IsNull()
	if !managed {
		want = want.withoutEveryone()
	}

	app := state.AppID.ValueString()
	c := r.data.Client
	defer dsmapppriv.LockApp(c, app)()

	ids, ok := prepare(ctx, c, app, want, &resp.Diagnostics)
	if !ok {
		return
	}

	if gone := replacedPrincipals(boundIDs(ctx, state, &resp.Diagnostics), ids); len(gone) > 0 {
		resp.Diagnostics.AddError("User or group was replaced outside Terraform",
			fmt.Sprintf("DSM lists %s under another ID: deleted and created again outside Terraform after the plan was made, and DSM "+
				"dropped the old one's rules. The provider will not give the new one rules planned for the old one. Run terraform plan "+
				"again: the refresh forgets the rules of %s, and the plan shows creating them again.", strings.Join(gone, ", "), app))

		return
	}

	have, err := readPolicy(ctx, c, app)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM application privileges before update", err)
		return
	}

	if !managed {
		have = have.withEveryoneOf(prior)
	}

	if !have.equal(prior) {
		resp.Diagnostics.AddError("Application privileges changed after the plan",
			fmt.Sprintf("The rules of %s in DSM differ from the ones this plan was made against, so applying it would overwrite a "+
				"change nobody reviewed. Run terraform plan again.", app))
		return
	}

	last := r.write(ctx, app, have, want, &resp.Diagnostics)
	if !managed {
		// As planned; the next refresh shows a change made since.
		last = last.withEveryoneOf(prior)
	}

	setPolicyState(ctx, &resp.State, resp.Identity, app, last, ids, &resp.Diagnostics)
}

// write makes the application's rules want, one confirmed call at a time: a call
// is sent only once DSM shows the one before it, so a lost reply does not leave
// the read-back waiting for rules nobody sent. It returns the rules last read,
// also after a failed write: that is what state takes. The everyone rule is
// left alone and out of the result when want has none.
func (r *appPrivilegesResource) write(ctx context.Context, app string, have, want policy, diags *diag.Diagnostics) policy {
	c := r.data.Client

	_, managed := want[everyoneKey]
	if !managed {
		have = have.withoutEveryone()
	}

	last := have

	for _, s := range have.stepsTo(want) {
		done := kit.Settle(ctx, diags, kit.Write{
			Summary: "Writing DSM application privileges",
			Err:     s.send(ctx, c, s.rules),
			Budget:  r.data.Budget(readBackBudget),
			Done: func(ctx context.Context) (bool, error) {
				p, err := readPolicy(ctx, c, app)
				if err != nil {
					return false, err
				}

				if !managed {
					p = p.withoutEveryone()
				}

				last = p

				return p.equal(s.after), nil
			},
			NotStored: fmt.Sprintf("The rules of %s read back differently from the ones written.", app),
		})
		if !done {
			break
		}
	}

	return last
}

func (r *appPrivilegesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state appPrivilegesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.AddWarning("Application privileges left in DSM",
		fmt.Sprintf("The rules of %s are no longer managed by Terraform. DSM keeps them as they are.", state.AppID.ValueString()))
}

func (r *appPrivilegesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("app_id"), path.Root("app_id"), req, resp)
}

// ruleObject returns a rule as state holds it.
func ruleObject(ctx context.Context, rule dsmapppriv.Rule, diags *diag.Diagnostics) types.Object {
	m := ruleModel{Access: types.StringValue(rule.Access()), AllowIPs: types.SetNull(types.StringType), DenyIPs: types.SetNull(types.StringType)}

	// An empty list reads as null, as a configuration leaves it out.
	if rule.Access() == dsmapppriv.AccessCustom {
		var d diag.Diagnostics
		if len(rule.AllowIP) > 0 {
			m.AllowIPs, d = types.SetValueFrom(ctx, types.StringType, rule.AllowIP)
			diags.Append(d...)
		}

		if len(rule.DenyIP) > 0 {
			m.DenyIPs, d = types.SetValueFrom(ctx, types.StringType, rule.DenyIP)
			diags.Append(d...)
		}
	}

	obj, d := types.ObjectValueFrom(ctx, ruleType.AttrTypes, m)
	diags.Append(d...)

	return obj
}

// setPolicyState writes the rules to state, with the ID of each user and group
// they name. The everyone rule is null when p has none.
func setPolicyState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, app string, p policy, ids principals, diags *diag.Diagnostics) {
	maps := map[string]map[string]attr.Value{dsmapppriv.TypeUser: {}, dsmapppriv.TypeGroup: {}}
	bound := map[string]map[string]attr.Value{dsmapppriv.TypeUser: {}, dsmapppriv.TypeGroup: {}}

	for k := range p {
		if id, ok := ids[k]; ok {
			bound[k.typ][k.name] = types.Int64Value(id)
		}
	}

	everyone := types.ObjectNull(ruleType.AttrTypes)

	for k, rule := range p {
		if k == everyoneKey {
			everyone = ruleObject(ctx, rule, diags)
			continue
		}

		maps[k.typ][k.name] = ruleObject(ctx, rule, diags)
	}

	users, d := types.MapValue(ruleType, maps[dsmapppriv.TypeUser])
	diags.Append(d...)
	groups, d := types.MapValue(ruleType, maps[dsmapppriv.TypeGroup])
	diags.Append(d...)

	userIDs, d := types.MapValue(types.Int64Type, bound[dsmapppriv.TypeUser])
	diags.Append(d...)
	groupIDs, d := types.MapValue(types.Int64Type, bound[dsmapppriv.TypeGroup])
	diags.Append(d...)

	diags.Append(state.Set(ctx, appPrivilegesResourceModel{
		ID:       types.StringValue(app),
		AppID:    types.StringValue(app),
		Users:    users,
		Groups:   groups,
		Everyone: everyone,
		UserIDs:  userIDs,
		GroupIDs: groupIDs,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, appPrivilegesIdentityModel{AppID: types.StringValue(app)})...)
	}
}
