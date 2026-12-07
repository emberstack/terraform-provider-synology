// Package apppriv holds synology_app_privileges: which local users and
// groups may use an application.
package apppriv

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"sort"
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
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmapppriv "github.com/emberstack/terraform-provider-synology/internal/dsm/apppriv"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// desktopApp is DSM itself: a rule there decides who may sign in, the
// provider's own account included.
const desktopApp = "SYNO.Desktop"

// The access levels.
const (
	accessAllow  = "allow"
	accessDeny   = "deny"
	accessCustom = "custom"
)

var (
	_ resource.ResourceWithConfigure      = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithImportState    = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithIdentity       = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*appPrivilegesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*appPrivilegesResource)(nil)
)

// everyoneGroup is the local group DSM puts every local user in.
const everyoneGroup = "users"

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
	UserIDs  types.Map    `tfsdk:"user_ids"`
	GroupIDs types.Map    `tfsdk:"group_ids"`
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
		Optional: true,
		Computed: true,
		Default:  mapdefault.StaticValue(types.MapValueMust(ruleType, map[string]attr.Value{})),
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"access": schema.StringAttribute{
					Description: "`allow` or `deny` from every address, or `custom` for the addresses in `allow_ips` and `deny_ips`. " +
						"Deny wins over allow.",
					Required: true,
				},
				"allow_ips": schema.SetAttribute{
					Description: "With `custom`: the addresses allowed, each an IPv4 address, an IPv4 network as " +
						"`address/dotted-mask` (`192.0.2.0/255.255.255.0`), an IPv6 address or an IPv6 network as `address/prefix`. " +
						"IPv6 is written as DSM stores it: lower case and shortened (`2001:db8::1`), and an IPv4-mapped address as IPv4.",
					ElementType: types.StringType,
					Optional:    true,
				},
				"deny_ips": schema.SetAttribute{
					Description: "With `custom`: the addresses denied, in the forms `allow_ips` takes.",
					ElementType: types.StringType,
					Optional:    true,
				},
			},
		},
	}
}

func (r *appPrivilegesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The rules of one application for local users and groups (Control Panel > Application Privileges). It is " +
			"authoritative for local users and groups: a rule of one the configuration does not list is removed. The default " +
			"privilege (the everyone rule) and rules of directory accounts are neither shown nor changed. Creating refuses to " +
			"remove or change a rule the application already has; import the resource to take the rules over. DSM itself " +
			"(`SYNO.Desktop`) is refused, because a rule there decides who may sign in. Rules for `admin` and `guest` are " +
			"refused, as in DSM's own dialog. A rule that denies the provider's own account the application, directly or through " +
			"a group it belongs to (`users` holds every user), is refused: `deny`, or `custom`, which may not list the provider's " +
			"address. Destroying the resource leaves the rules in DSM as they are. DSM drops the rules of a deleted user or " +
			"group, so the rules are bound to the IDs of the users and groups they name (`user_ids`, `group_ids`).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The application's ID.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"app_id": schema.StringAttribute{
				Description: "The application's ID, such as `SYNO.FTP` or `SYNO.SDS.App.FileStation3.Instance`; one DSM lists for " +
					"local accounts. Changing it forgets the old application's rules, leaving them in DSM.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"users":     ruleMap("user"),
			"groups":    ruleMap("group"),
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

// stored returns the form DSM stores an address entry in, and false for an
// entry DSM's dialog does not accept: an IPv4 address or network with a
// dotted mask, or an IPv6 address or network with a prefix length. 0.0.0.0
// stands for every address. DSM writes IPv6 in lower case and shortened, and
// an IPv4-mapped IPv6 address as IPv4; it keeps host bits under a mask or a
// prefix, and a /255.255.255.255 mask, as sent (DSM 7.4.1, probed).
func stored(v string) (string, bool) {
	addr, mask, hasMask := strings.Cut(v, "/")

	a, err := netip.ParseAddr(addr)
	if err != nil || a.Zone() != "" {
		return "", false
	}

	if a.Is4In6() {
		if hasMask {
			return "", false
		}

		return a.Unmap().String(), true
	}

	if !hasMask {
		return a.String(), true
	}

	if a.Is6() {
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return "", false
		}

		return p.String(), true
	}

	m, err := netip.ParseAddr(mask)
	if err != nil || !m.Is4() {
		return "", false
	}

	// A mask is ones, then zeros.
	b := m.As4()
	bits := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])

	if bits == 0 || (^bits)&(^bits+1) != 0 {
		return "", false
	}

	return a.String() + "/" + m.String(), true
}

func (r *appPrivilegesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.AppID.ValueString() == desktopApp {
		resp.Diagnostics.AddAttributeError(path.Root("app_id"), "DSM's own privileges are not managed",
			"A rule for SYNO.Desktop decides who may sign in to DSM, the provider's own account included, so the provider refuses it. Change it in DSM.")
	}

	for attribute, m := range map[string]types.Map{"users": config.Users, "groups": config.Groups} {
		for name, rule := range knownRules(ctx, m, &resp.Diagnostics) {
			at := path.Root(attribute).AtMapKey(name)

			if attribute == "users" && (strings.EqualFold(name, "admin") || strings.EqualFold(name, "guest")) {
				resp.Diagnostics.AddAttributeError(at, "Built-in account", fmt.Sprintf("%q is a built-in DSM account; DSM's own dialog gives it no rule.", name))
			}

			resp.Diagnostics.Append(validateRule(at, rule)...)
		}
	}
}

// knownRules reads the rules of a map whose rule objects are known; an
// unknown or null map, or an unknown rule, is left out.
func knownRules(ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]ruleModel {
	out := map[string]ruleModel{}
	if m.IsNull() || m.IsUnknown() {
		return out
	}

	for name, e := range m.Elements() {
		obj, ok := e.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}

		var rule ruleModel
		diags.Append(obj.As(ctx, &rule, basetypes.ObjectAsOptions{})...)
		out[name] = rule
	}

	return out
}

func validateRule(at path.Path, rule ruleModel) diag.Diagnostics {
	var diags diag.Diagnostics

	allow, allowKnown := knownStrings(rule.AllowIPs)
	deny, denyKnown := knownStrings(rule.DenyIPs)

	// Each check needs the whole rule.
	if rule.Access.IsUnknown() || !allowKnown || !denyKnown {
		return diags
	}

	switch rule.Access.ValueString() {
	case accessAllow, accessDeny:
		if !rule.AllowIPs.IsNull() || !rule.DenyIPs.IsNull() {
			diags.AddAttributeError(at, "Addresses without custom access", "allow_ips and deny_ips are only for access = \"custom\".")
		}
	case accessCustom:
		if (!rule.AllowIPs.IsNull() && len(allow) == 0) || (!rule.DenyIPs.IsNull() && len(deny) == 0) {
			diags.AddAttributeError(at, "Empty address list", "Leave out allow_ips or deny_ips instead of setting it to an empty set.")
		}

		if len(allow)+len(deny) == 0 {
			diags.AddAttributeError(at, "Custom access without addresses", "access = \"custom\" needs at least one entry in allow_ips or deny_ips.")
		}

		if r := (dsmapppriv.Rule{AllowIP: allow, DenyIP: deny}); r.Access() != accessCustom {
			diags.AddAttributeError(at, "Custom access that is "+r.Access(), fmt.Sprintf("These addresses mean %q for every address; write access = %q.", r.Access(), r.Access()))
		}

		for _, a := range append(slices.Clone(allow), deny...) {
			switch form, ok := stored(a); {
			case !ok:
				diags.AddAttributeError(at, "Invalid address",
					fmt.Sprintf("%q is not an IPv4 address, an IPv4 network with a dotted mask, an IPv6 address or an IPv6 network with a prefix length.", a))
			case form != a:
				diags.AddAttributeError(at, "Address not in the form DSM stores",
					fmt.Sprintf("DSM stores %q as %q, so the plan would never match it; write %q.", a, form, form))
			}
		}
	default:
		diags.AddAttributeError(at.AtName("access"), "Invalid access", fmt.Sprintf("access must be allow, deny or custom; got %q.", rule.Access.ValueString()))
	}

	return diags
}

// strings2 reads a known set of strings, or nothing for a null one.
func strings2(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}

	var out []string
	diags.Append(s.ElementsAs(ctx, &out, false)...)

	return out
}

// knownStrings reads a set of strings that may not be known yet: nothing for
// a null set, and false while the set or one of its elements is unknown.
func knownStrings(s types.Set) ([]string, bool) {
	if s.IsUnknown() {
		return nil, false
	}

	var out []string

	for _, e := range s.Elements() {
		v, ok := e.(types.String)
		if !ok || v.IsUnknown() {
			return nil, false
		}

		out = append(out, v.ValueString())
	}

	return out, true
}

// ModifyPlan refuses rules that would deny the provider's own account the
// application, and keeps the principals' IDs while the plan names the same
// principals.
func (r *appPrivilegesResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	access := map[key]string{}

	for typ, m := range map[string]types.Map{dsmapppriv.TypeUser: plan.Users, dsmapppriv.TypeGroup: plan.Groups} {
		for name, rule := range knownRules(ctx, m, &resp.Diagnostics) {
			if !rule.Access.IsUnknown() {
				access[key{typ, name}] = rule.Access.ValueString()
			}
		}
	}

	resp.Diagnostics.Append(r.selfRefusal(ctx, access)...)

	if req.State.Raw.IsNull() {
		return
	}

	var state appPrivilegesResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The IDs change only with the principals the rules name. State written
	// before the IDs existed holds none (until a refresh binds them), and
	// every apply writes a map, so a null one stays unknown in the plan.
	if sameKeys(plan.Users, state.Users) && known(state.UserIDs) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("user_ids"), state.UserIDs)...)
	}

	if sameKeys(plan.Groups, state.Groups) && known(state.GroupIDs) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("group_ids"), state.GroupIDs)...)
	}
}

// known reports whether a map is neither null nor unknown.
func known(m types.Map) bool {
	return !m.IsNull() && !m.IsUnknown()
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

// selfRefusal returns an error for each rule, by principal and access, that
// could deny the provider's own account the application: deny, or custom,
// which may not list the address the provider connects from, for the
// account itself or a group it belongs to. Membership is read from DSM; a
// group DSM does not have yet is checked again at apply.
func (r *appPrivilegesResource) selfRefusal(ctx context.Context, access map[key]string) diag.Diagnostics {
	var diags diag.Diagnostics

	if r.data == nil || r.data.Client == nil {
		return diags
	}

	c := r.data.Client
	keys := make([]key, 0, len(access))

	for k, a := range access {
		if a == accessDeny || a == accessCustom {
			keys = append(keys, k)
		}
	}

	sort.Slice(keys, func(i, j int) bool { return keys[i].typ+keys[i].name < keys[j].typ+keys[j].name })

	for _, k := range keys {
		at := path.Root(k.typ + "s").AtMapKey(k.name)

		switch k.typ {
		case dsmapppriv.TypeUser:
			if dsmuser.IsSessionUser(c, k.name) {
				diags.AddAttributeError(at, "The provider's own account is never denied an application",
					fmt.Sprintf("%q is the account the provider signs in with; a %s rule could deny it the application. Use access = \"allow\", "+
						"or change the rule in DSM.", k.name, access[k]))
			}
		case dsmapppriv.TypeGroup:
			member := strings.EqualFold(k.name, everyoneGroup)

			if !member {
				members, err := dsmgroup.Members(ctx, c, k.name)
				if err != nil {
					if client.ErrorCode(err) != dsmgroup.CodeNotFound {
						kit.AddError(&diags, "Reading DSM group members", err)
					}

					continue
				}

				member = slices.ContainsFunc(members, func(m string) bool { return dsmuser.IsSessionUser(c, m) })
			}

			if member {
				diags.AddAttributeError(at, "The provider's own account is never denied an application",
					fmt.Sprintf("The provider's own account is a member of %q, so a %s rule on it could deny the provider the application. "+
						"Use access = \"allow\", or change the rule in DSM.", k.name, access[k]))
			}
		}
	}

	return diags
}

// principals holds the IDs of DSM's local users and groups, by name.
type principals map[key]int64

// readPrincipals reads the uid of every local user and the gid of every
// local group.
func readPrincipals(ctx context.Context, c *client.Client) (principals, error) {
	users, err := dsmuser.List(ctx, c)
	if err != nil {
		return nil, err
	}

	groups, err := dsmgroup.List(ctx, c)
	if err != nil {
		return nil, err
	}

	ids := principals{}

	for _, u := range users {
		if u.Name != nil && u.UID != nil {
			ids[key{dsmapppriv.TypeUser, *u.Name}] = *u.UID
		}
	}

	for _, g := range groups {
		if g.Name != nil && g.GID != nil {
			ids[key{dsmapppriv.TypeGroup, *g.Name}] = *g.GID
		}
	}

	return ids, nil
}

// boundIDs reads the IDs state binds the rules to; none for state written
// before they existed, or by an import.
func boundIDs(ctx context.Context, m appPrivilegesResourceModel, diags *diag.Diagnostics) principals {
	out := principals{}

	for typ, ids := range map[string]types.Map{dsmapppriv.TypeUser: m.UserIDs, dsmapppriv.TypeGroup: m.GroupIDs} {
		if ids.IsNull() || ids.IsUnknown() {
			continue
		}

		var byName map[string]int64
		diags.Append(ids.ElementsAs(ctx, &byName, false)...)

		for name, id := range byName {
			out[key{typ, name}] = id
		}
	}

	return out
}

// replacedPrincipals returns, sorted, the principals state binds to an ID
// DSM now lists under another: deleted and created again under the name.
func replacedPrincipals(bound, now principals) []string {
	var out []string

	for k, id := range bound {
		if have, ok := now[k]; ok && have != id {
			out = append(out, fmt.Sprintf("%s %q (%s %d, state has %d)", k.typ, k.name, idName(k.typ), have, id))
		}
	}

	sort.Strings(out)

	return out
}

func idName(typ string) string {
	if typ == dsmapppriv.TypeGroup {
		return "gid"
	}

	return "uid"
}

// key names one principal's rule.
type key struct{ typ, name string }

// policy is the rules of local users and groups for one application, by
// principal.
type policy map[key]dsmapppriv.Rule

// readPolicy reads the rules of local users and groups; the default rule and
// directory accounts' rules are left out.
func readPolicy(ctx context.Context, c *client.Client, app string) (policy, error) {
	rules, err := dsmapppriv.Rules(ctx, c, app)
	if err != nil {
		return nil, err
	}

	p := policy{}
	for _, r := range rules {
		if r.Type == dsmapppriv.TypeUser || r.Type == dsmapppriv.TypeGroup {
			p[key{r.Type, r.Name}] = r
		}
	}

	return p, nil
}

func sameRule(a, b dsmapppriv.Rule) bool {
	sorted := func(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }

	return a.Type == b.Type && a.Name == b.Name && slices.Equal(sorted(a.AllowIP), sorted(b.AllowIP)) && slices.Equal(sorted(a.DenyIP), sorted(b.DenyIP))
}

func (p policy) equal(q policy) bool {
	if len(p) != len(q) {
		return false
	}

	for k, r := range p {
		if other, ok := q[k]; !ok || !sameRule(r, other) {
			return false
		}
	}

	return true
}

// planned builds the policy a model describes.
func planned(ctx context.Context, m appPrivilegesResourceModel, diags *diag.Diagnostics) policy {
	app := m.AppID.ValueString()
	p := policy{}

	for typ, rules := range map[string]types.Map{dsmapppriv.TypeUser: m.Users, dsmapppriv.TypeGroup: m.Groups} {
		if rules.IsNull() {
			continue
		}

		var entries map[string]ruleModel
		diags.Append(rules.ElementsAs(ctx, &entries, false)...)

		for name, rule := range entries {
			r := dsmapppriv.Rule{Type: typ, Name: name, AppID: app, AllowIP: []string{}, DenyIP: []string{}}

			switch rule.Access.ValueString() {
			case accessAllow:
				r.AllowIP = []string{dsmapppriv.AnyAddress}
			case accessDeny:
				r.DenyIP = []string{dsmapppriv.AnyAddress}
			default:
				r.AllowIP, r.DenyIP = strings2(ctx, rule.AllowIPs, diags), strings2(ctx, rule.DenyIPs, diags)
				if r.AllowIP == nil {
					r.AllowIP = []string{}
				}

				if r.DenyIP == nil {
					r.DenyIP = []string{}
				}
			}

			p[key{typ, name}] = r
		}
	}

	return p
}

func (r *appPrivilegesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan appPrivilegesResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	want := planned(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	app := plan.AppID.ValueString()
	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.AppPriv.Rule:"+app)()

	ids, ok := r.checkApp(ctx, app, want, &resp.Diagnostics)
	if !ok {
		return
	}

	have, err := readPolicy(ctx, c, app)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM application privileges before create", err)
		return
	}

	// Never adopt: a plan for a new resource cannot show what it would
	// remove or change.
	var taken []string
	for k, rule := range have {
		if w, ok := want[k]; !ok || !sameRule(w, rule) {
			taken = append(taken, k.typ+" "+fmt.Sprintf("%q", k.name))
		}
	}

	if len(taken) > 0 {
		sort.Strings(taken)
		resp.Diagnostics.AddError("The application already has rules",
			fmt.Sprintf("%s has rules for %s that this configuration would remove or change. Creating the resource would change them "+
				"unseen; import it with an import block to see them in the plan.", app, strings.Join(taken, ", ")))
		return
	}

	r.write(ctx, app, ids, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Writing DSM application privileges")
}

// checkApp checks that DSM lists the application for local accounts, that it
// takes addresses where a rule has them, that every principal exists, and
// that no rule denies the provider's own account the application. It returns
// the IDs of DSM's users and groups.
func (r *appPrivilegesResource) checkApp(ctx context.Context, app string, want policy, diags *diag.Diagnostics) (principals, bool) {
	c := r.data.Client

	if app == desktopApp {
		diags.AddAttributeError(path.Root("app_id"), "DSM's own privileges are not managed", "A rule for SYNO.Desktop decides who may sign in to DSM.")
		return nil, false
	}

	apps, err := dsmapppriv.Apps(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM applications", err)
		return nil, false
	}

	i := slices.IndexFunc(apps, func(a dsmapppriv.App) bool { return a.ID == app })
	if i < 0 || !apps[i].Local {
		diags.AddAttributeError(path.Root("app_id"), "No such application",
			fmt.Sprintf("DSM lists no application %q whose privileges local accounts can have (Control Panel > Application Privileges).", app))
		return nil, false
	}

	ids, err := readPrincipals(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM users and groups", err)
		return nil, false
	}

	ok := true
	access := map[key]string{}

	for k, rule := range want {
		access[k] = rule.Access()

		if _, found := ids[k]; !found {
			diags.AddAttributeError(path.Root(k.typ+"s").AtMapKey(k.name), "No such "+k.typ, fmt.Sprintf("DSM has no local %s named exactly %q.", k.typ, k.name))
			ok = false
		}

		if rule.Access() == accessCustom && !apps[i].SupportIP {
			diags.AddAttributeError(path.Root(k.typ+"s").AtMapKey(k.name), "Custom access is not offered",
				fmt.Sprintf("%s takes no address rules; use allow or deny.", app))
			ok = false
		}
	}

	// Checked again here, against DSM's membership now.
	if refusal := r.selfRefusal(ctx, access); refusal.HasError() {
		diags.Append(refusal...)
		ok = false
	}

	return ids, ok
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

	want := planned(ctx, plan, &resp.Diagnostics)
	prior := planned(ctx, state, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	app := state.AppID.ValueString()
	c := r.data.Client
	defer dsm.Serialize(c, "SYNO.Core.AppPriv.Rule:"+app)()

	ids, ok := r.checkApp(ctx, app, want, &resp.Diagnostics)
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

	if !have.equal(prior) {
		resp.Diagnostics.AddError("Application privileges changed after the plan",
			fmt.Sprintf("The rules of %s in DSM differ from the ones this plan was made against, so applying it would overwrite a "+
				"change nobody reviewed. Run terraform plan again.", app))
		return
	}

	r.write(ctx, app, ids, have, want, &resp.State, resp.Identity, &resp.Diagnostics, "Writing DSM application privileges")
}

// write makes the application's rules want. Rules that deny or restrict go
// first, removals next, and rules that allow from everywhere last, so no
// principal holds more access between the calls than either policy grants.
// State takes the last read, also after a failed write.
func (r *appPrivilegesResource) write(ctx context.Context, app string, ids principals, have, want policy, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics, summary string) {
	c := r.data.Client

	var restrict, allow, remove []dsmapppriv.Rule

	for _, k := range sortedKeys(want) {
		rule := want[k]
		if old, ok := have[k]; ok && sameRule(old, rule) {
			continue
		}

		if rule.Access() == accessAllow {
			allow = append(allow, rule)
		} else {
			restrict = append(restrict, rule)
		}
	}

	for _, k := range sortedKeys(have) {
		if _, ok := want[k]; !ok {
			remove = append(remove, have[k])
		}
	}

	last := have

	var writeErr error

	for _, step := range []struct {
		rules []dsmapppriv.Rule
		send  func(context.Context, *client.Client, []dsmapppriv.Rule) error
	}{{restrict, dsmapppriv.SetRules}, {remove, dsmapppriv.DeleteRules}, {allow, dsmapppriv.SetRules}} {
		if len(step.rules) == 0 || writeErr != nil {
			continue
		}

		writeErr = step.send(ctx, c, step.rules)
	}

	if len(restrict)+len(allow)+len(remove) > 0 {
		kit.Settle(ctx, diags, kit.Write{
			Summary: summary,
			Err:     writeErr,
			Budget:  r.data.Budget(readBackBudget),
			Done: func(ctx context.Context) (bool, error) {
				p, err := readPolicy(ctx, c, app)
				if err != nil {
					return false, err
				}

				last = p

				return p.equal(want), nil
			},
			NotStored: fmt.Sprintf("The rules of %s read back differently from the configuration.", app),
		})
	}

	setPolicyState(ctx, state, identity, app, last, ids, diags)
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

func sortedKeys(p policy) []key {
	keys := make([]key, 0, len(p))
	for k := range p {
		keys = append(keys, k)
	}

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].typ != keys[j].typ {
			return keys[i].typ < keys[j].typ
		}

		return keys[i].name < keys[j].name
	})

	return keys
}

// setPolicyState writes the rules to state, with the ID of each principal
// they name.
func setPolicyState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, app string, p policy, ids principals, diags *diag.Diagnostics) {
	maps := map[string]map[string]attr.Value{dsmapppriv.TypeUser: {}, dsmapppriv.TypeGroup: {}}
	bound := map[string]map[string]attr.Value{dsmapppriv.TypeUser: {}, dsmapppriv.TypeGroup: {}}

	for k := range p {
		if id, ok := ids[k]; ok {
			bound[k.typ][k.name] = types.Int64Value(id)
		}
	}

	for k, rule := range p {
		m := ruleModel{Access: types.StringValue(rule.Access()), AllowIPs: types.SetNull(types.StringType), DenyIPs: types.SetNull(types.StringType)}

		// An empty list reads as null, as a configuration leaves it out.
		if rule.Access() == accessCustom {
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
		maps[k.typ][k.name] = obj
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
		UserIDs:  userIDs,
		GroupIDs: groupIDs,
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, appPrivilegesIdentityModel{AppID: types.StringValue(app)})...)
	}
}
