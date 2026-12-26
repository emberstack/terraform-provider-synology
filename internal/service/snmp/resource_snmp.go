package snmp

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsnmp "github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a write waits for DSM to show it.
const readBackBudget = 30 * time.Second

// group is the setting group's name: the id, identity and import ID.
const group = "snmp"

var (
	_ resource.ResourceWithConfigure      = (*snmpResource)(nil)
	_ resource.ResourceWithIdentity       = (*snmpResource)(nil)
	_ resource.ResourceWithImportState    = (*snmpResource)(nil)
	_ resource.ResourceWithValidateConfig = (*snmpResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*snmpResource)(nil)
)

// NewSNMPResource returns the synology_snmp resource.
func NewSNMPResource() resource.Resource {
	return &snmpResource{}
}

type snmpResource struct {
	data *kit.ProviderData
}

type snmpModel struct {
	ID                         types.String `tfsdk:"id"`
	Enabled                    types.Bool   `tfsdk:"enabled"`
	V1V2CEnabled               types.Bool   `tfsdk:"v1v2c_enabled"`
	CommunityWO                types.String `tfsdk:"community_wo"`
	CommunityWOVersion         types.Int64  `tfsdk:"community_wo_version"`
	V3Enabled                  types.Bool   `tfsdk:"v3_enabled"`
	V3Username                 types.String `tfsdk:"v3_username"`
	V3AuthProtocol             types.String `tfsdk:"v3_auth_protocol"`
	V3AuthPasswordWO           types.String `tfsdk:"v3_auth_password_wo"`
	V3AuthPasswordWOVersion    types.Int64  `tfsdk:"v3_auth_password_wo_version"`
	V3PrivacyEnabled           types.Bool   `tfsdk:"v3_privacy_enabled"`
	V3PrivacyProtocol          types.String `tfsdk:"v3_privacy_protocol"`
	V3PrivacyPasswordWO        types.String `tfsdk:"v3_privacy_password_wo"`
	V3PrivacyPasswordWOVersion types.Int64  `tfsdk:"v3_privacy_password_wo_version"`
	SystemName                 types.String `tfsdk:"system_name"`
	Location                   types.String `tfsdk:"location"`
	Contact                    types.String `tfsdk:"contact"`
}

// charset is what DSM accepts in the community, the SNMPv3 user name and
// the SNMPv3 passwords.
var charset = regexp.MustCompile("^[0-9a-zA-Z~`!@#$%^&*()_\\-+=|/{\\[}\\];:<>,.?]+$")

func (r *snmpResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_snmp"
}

func boolSetting(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
}

func stringSetting(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
}

func secretAttribute(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, WriteOnly: true, Sensitive: true}
}

func secretVersionAttribute(of string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Description: "Version of `" + of + "`. Change it to send the value again; turning its protocol on may send it too. A new version is saved " +
			"only when DSM answered the write that carried the value without an error, since the provider does not read secrets back; " +
			"otherwise the next apply sends the value again.",
		Optional: true,
	}
}

func (r *snmpResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's SNMP agent (Control Panel > Terminal & SNMP > SNMP). Secrets are write-only: the v1/v2c community and " +
			"the SNMPv3 passwords never reach state, and DSM's copy of the community is never read into it. DSM ignores the system " +
			"name, location and contact while SNMP is off. The provider sends the community only while v1/v2c is on, and the SNMPv3 " +
			"settings only while SNMPv3 is on. So changing a setting needs its switch on, in the configuration or already in DSM. " + kit.SettingsDescription(group),
		Attributes: map[string]schema.Attribute{
			"id":      kit.SettingsIDAttribute(group),
			"enabled": boolSetting("Whether the SNMP agent runs. While true, SNMP v1/v2c or SNMPv3 must be on too."),
			"v1v2c_enabled": boolSetting("Whether the agent answers SNMP v1 and v2c, authenticated by the community alone, sent in clear text. " +
				"DSM turns it off while SNMP is off, so true needs `enabled` true; " +
				"with `enabled` unset while DSM has SNMP off, the apply refuses it before writing."),
			"community_wo": secretAttribute("The v1/v2c read-only community, write-only: letters, digits and the symbols " +
				"``~`!@#$%^&*()_-+=|/{[}];:<>,.?``. Needed when v1/v2c is turned on while DSM holds no community; afterwards sent " +
				"only when `community_wo_version` changes."),
			"community_wo_version": secretVersionAttribute("community_wo"),
			"v3_enabled": boolSetting("Whether the agent answers SNMPv3. DSM turns it off while SNMP is off, so true needs `enabled` true; " +
				"with `enabled` unset while DSM has SNMP off, the apply refuses it before writing."),
			"v3_username":      stringSetting("The SNMPv3 user name, from the same characters as the community."),
			"v3_auth_protocol": stringSetting("The SNMPv3 authentication protocol: `MD5` or `SHA`."),
			"v3_auth_password_wo": secretAttribute("The SNMPv3 authentication password, write-only: at least 8 characters from the same set. " +
				"DSM accepts one longer than its own page allows, but nothing can read the password back, so the provider cannot " +
				"confirm that DSM stored it whole. " +
				"Needed when SNMPv3 is turned on while DSM holds no SNMPv3 user. Sent when SNMPv3 is turned on, and when " +
				"`v3_auth_password_wo_version` changes."),
			"v3_auth_password_wo_version": secretVersionAttribute("v3_auth_password_wo"),
			"v3_privacy_enabled":          boolSetting("Whether SNMPv3 traffic is encrypted."),
			"v3_privacy_protocol":         stringSetting("The SNMPv3 encryption protocol: `DES` or `AES`."),
			"v3_privacy_password_wo": secretAttribute("The SNMPv3 encryption password, write-only: at least 8 characters from the same set. " +
				"DSM accepts one longer than its own page allows, but nothing can read the password back, so the provider cannot " +
				"confirm that DSM stored it whole. " +
				"Needed when `v3_privacy_enabled` turns privacy on. Sent when privacy is turned on, and when " +
				"`v3_privacy_password_wo_version` changes."),
			"v3_privacy_password_wo_version": secretVersionAttribute("v3_privacy_password_wo"),
			"system_name":                    stringSetting("The system name the agent reports."),
			"location":                       stringSetting("The location the agent reports."),
			"contact":                        stringSetting("The contact the agent reports."),
		},
	}
}

func (r *snmpResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(group)
}

func (r *snmpResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// value is a configuration value: set or not, known or not.
type value interface {
	IsNull() bool
	IsUnknown() bool
}

func isFalse(v types.Bool) bool { return kit.Known(v) && !v.ValueBool() }

func isTrue(v types.Bool) bool { return kit.Known(v) && v.ValueBool() }

// ValidateConfig checks values, secrets with their versions, and that no
// setting comes with its switch configured off. A switch left unset may be on
// in DSM, so the apply checks it.
func (r *snmpResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m snmpModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	d := &resp.Diagnostics

	pairs := []struct {
		secret  types.String
		version types.Int64
		name    string
	}{
		{m.CommunityWO, m.CommunityWOVersion, "community_wo"},
		{m.V3AuthPasswordWO, m.V3AuthPasswordWOVersion, "v3_auth_password_wo"},
		{m.V3PrivacyPasswordWO, m.V3PrivacyPasswordWOVersion, "v3_privacy_password_wo"},
	}
	for _, p := range pairs {
		kit.CheckSecretVersion(p.name, p.secret, p.version, d)
	}

	checkText := func(v types.String, name string, minLen int) {
		if kit.Known(v) && (len(v.ValueString()) < minLen || !charset.MatchString(v.ValueString())) {
			d.AddAttributeError(path.Root(name), "Invalid "+name,
				fmt.Sprintf("%s has at least %d of these: letters, digits and the symbols ~`!@#$%%^&*()_-+=|/{[}];:<>,.?", name, minLen))
		}
	}

	checkText(m.CommunityWO, "community_wo", 1)
	checkText(m.V3Username, "v3_username", 1)

	// DSM acknowledges a shorter password, but SNMPv3 itself has no key for
	// one (RFC 3414).
	checkText(m.V3AuthPasswordWO, "v3_auth_password_wo", 8)
	checkText(m.V3PrivacyPasswordWO, "v3_privacy_password_wo", 8)

	kit.CheckOneOf(d, path.Root("v3_auth_protocol"), kit.StringPtr(m.V3AuthProtocol), dsmsnmp.AuthProtocols...)
	kit.CheckOneOf(d, path.Root("v3_privacy_protocol"), kit.StringPtr(m.V3PrivacyProtocol), dsmsnmp.PrivacyProtocols...)

	checkSwitches(m, d)
}

// checkSwitches refuses a setting configured with the switch it needs
// configured off, and SNMP on with every protocol off.
func checkSwitches(m snmpModel, d *diag.Diagnostics) {
	if isTrue(m.Enabled) && isFalse(m.V1V2CEnabled) && isFalse(m.V3Enabled) {
		d.AddAttributeError(path.Root("enabled"), "SNMP needs a protocol", "With enabled = true, turn on v1v2c_enabled, v3_enabled or both.")
	}

	// DSM turns both protocols off with SNMP, so one configured on with SNMP
	// configured off could never show.
	if isFalse(m.Enabled) {
		for _, p := range []struct {
			v    types.Bool
			name string
		}{{m.V1V2CEnabled, "v1v2c_enabled"}, {m.V3Enabled, "v3_enabled"}} {
			if isTrue(p.v) {
				d.AddAttributeError(path.Root(p.name), p.name+" needs enabled = true",
					"DSM turns "+p.name+" off while SNMP is off, so configure enabled = true with it, or set it to false.")
			}
		}
	}

	needs := func(on types.Bool, onName, why string, attrs map[string]bool) {
		if !isFalse(on) {
			return
		}

		for _, name := range slices.Sorted(maps.Keys(attrs)) {
			if attrs[name] {
				d.AddAttributeError(path.Root(name), name+" needs "+onName+" = true",
					why+", so configure "+onName+" = true with "+name+", or leave it unset.")
			}
		}
	}

	needs(m.Enabled, "enabled", "DSM ignores the system name, location and contact while SNMP is off", map[string]bool{
		"system_name": !m.SystemName.IsNull(), "location": !m.Location.IsNull(), "contact": !m.Contact.IsNull(),
	})
	needs(m.V1V2CEnabled, "v1v2c_enabled", "The provider sends the community only while v1/v2c is on",
		map[string]bool{"community_wo": !m.CommunityWO.IsNull()})
	needs(m.V3Enabled, "v3_enabled", "The provider sends the SNMPv3 settings only while SNMPv3 is on", map[string]bool{
		"v3_username": !m.V3Username.IsNull(), "v3_auth_protocol": !m.V3AuthProtocol.IsNull(),
		"v3_auth_password_wo": !m.V3AuthPasswordWO.IsNull(), "v3_privacy_enabled": !m.V3PrivacyEnabled.IsNull(),
	})
	needs(m.V3PrivacyEnabled, "v3_privacy_enabled", "The provider sends the privacy settings only while privacy is on", map[string]bool{
		"v3_privacy_protocol": !m.V3PrivacyProtocol.IsNull(), "v3_privacy_password_wo": !m.V3PrivacyPasswordWO.IsNull(),
	})
}

// ModifyPlan plans what DSM does to the settings the configuration leaves
// unset when a switch changes: turning SNMP off turns v1/v2c and SNMPv3 off
// too, and turning SNMPv3 on makes DSM show its protocol and privacy settings,
// which it leaves out until SNMPv3 has been configured once.
func (r *snmpResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var config, plan, state snmpModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	set := func(name string, configured value, planned any) {
		if configured.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(name), planned)...)
		}
	}

	if isFalse(plan.Enabled) {
		set("v1v2c_enabled", config.V1V2CEnabled, types.BoolValue(false))
		set("v3_enabled", config.V3Enabled, types.BoolValue(false))
	}

	// A switch not known yet may turn SNMP off.
	if plan.Enabled.IsUnknown() {
		set("v1v2c_enabled", config.V1V2CEnabled, types.BoolUnknown())
		set("v3_enabled", config.V3Enabled, types.BoolUnknown())
	}

	// A switch not known yet may turn SNMPv3 on.
	if config.V3Enabled.IsNull() || isFalse(plan.V3Enabled) || isTrue(state.V3Enabled) {
		return
	}

	set("v3_auth_protocol", config.V3AuthProtocol, types.StringUnknown())
	set("v3_privacy_enabled", config.V3PrivacyEnabled, types.BoolUnknown())
	set("v3_privacy_protocol", config.V3PrivacyProtocol, types.StringUnknown())
}

// toState writes what DSM shows into m, leaving the secrets' versions to the
// caller.
func toState(m *snmpModel, s dsmsnmp.Settings) {
	m.ID = types.StringValue(group)
	m.Enabled = types.BoolPointerValue(s.Enabled)
	m.V1V2CEnabled = types.BoolPointerValue(s.V1V2CEnabled)
	m.V3Enabled = types.BoolPointerValue(s.V3Enabled)
	m.V3Username = types.StringPointerValue(s.V3User)
	m.V3AuthProtocol = types.StringPointerValue(s.V3AuthProtocol)
	m.V3PrivacyEnabled = types.BoolPointerValue(s.V3Privacy)
	m.V3PrivacyProtocol = types.StringPointerValue(s.V3PrivacyType)
	m.SystemName = types.StringPointerValue(s.SystemName)
	m.Location = types.StringPointerValue(s.Location)
	m.Contact = types.StringPointerValue(s.Contact)
	m.CommunityWO = types.StringNull()
	m.V3AuthPasswordWO = types.StringNull()
	m.V3PrivacyPasswordWO = types.StringNull()
}

// boolOr is the configured value, or DSM's when the configuration leaves it
// unset.
func boolOr(v types.Bool, have *bool) bool {
	if kit.Known(v) {
		return v.ValueBool()
	}

	return have != nil && *have
}

// savedVersion is the version of a secret state holds after an apply: the
// configured one, except that a new version is kept out until DSM took the
// secret, so the next apply sends it again.
func savedVersion(config, prior types.Int64, taken bool) types.Int64 {
	if kit.SecretRotates(config, prior) && !taken {
		return prior
	}

	return config
}

// buildWrite builds the write that makes DSM show config, and reports false
// when nothing differs and no secret is due. A configured setting is sent,
// already what DSM shows, or refused with an error: none is left out silently.
func buildWrite(config, prior snmpModel, cur dsmsnmp.Settings) (dsmsnmp.Write, bool, error) {
	var w dsmsnmp.Write

	for _, part := range []func(w *dsmsnmp.Write, config, prior snmpModel, cur dsmsnmp.Settings) error{
		switchesWrite, descriptionWrite, communityWrite, v3Write, privacyWrite,
	} {
		if err := part(&w, config, prior, cur); err != nil {
			return dsmsnmp.Write{}, false, err
		}
	}

	return w, changes(w, cur), nil
}

// changes reports whether w carries a secret or a value DSM does not show.
func changes(w dsmsnmp.Write, cur dsmsnmp.Settings) bool {
	return carriesSecret(w) ||
		kit.Differs(&w.Enabled, cur.Enabled) || kit.Differs(&w.V1V2CEnabled, cur.V1V2CEnabled) || kit.Differs(&w.V3Enabled, cur.V3Enabled) ||
		kit.Differs(w.V3User, cur.V3User) || kit.Differs(w.V3AuthProtocol, cur.V3AuthProtocol) ||
		kit.Differs(w.V3Privacy, cur.V3Privacy) || kit.Differs(w.V3PrivacyType, cur.V3PrivacyType) ||
		kit.Differs(w.SystemName, cur.SystemName) || kit.Differs(w.Location, cur.Location) || kit.Differs(w.Contact, cur.Contact)
}

func carriesSecret(w dsmsnmp.Write) bool {
	return !w.Community.IsZero() || !w.V3AuthPassword.IsZero() || !w.V3PrivacyPassword.IsZero()
}

// needsSwitch refuses the settings due to change while their switch is off
// after the write, since the write leaves them out.
func needsSwitch(name string, due map[string]bool) error {
	for _, attribute := range slices.Sorted(maps.Keys(due)) {
		if due[attribute] {
			return kit.Problemf("%s needs %s = true: without it the switch is off, and the setting is not sent. "+
				"Configure %s = true, or leave %s unset", attribute, name, name, attribute)
		}
	}

	return nil
}

// switchesWrite sets the three switches, which every write carries. DSM turns
// both protocols off with SNMP.
func switchesWrite(w *dsmsnmp.Write, config, _ snmpModel, cur dsmsnmp.Settings) error {
	w.Enabled = boolOr(config.Enabled, cur.Enabled)

	if !w.Enabled {
		if isTrue(config.V1V2CEnabled) || isTrue(config.V3Enabled) {
			return kit.Problemf("SNMP is off in DSM, which turns v1/v2c and SNMPv3 off with it: configure enabled = true to turn a protocol on")
		}

		return nil
	}

	w.V1V2CEnabled = boolOr(config.V1V2CEnabled, cur.V1V2CEnabled)
	w.V3Enabled = boolOr(config.V3Enabled, cur.V3Enabled)

	if !w.V1V2CEnabled && !w.V3Enabled {
		return kit.Problemf("SNMP cannot be on with neither v1/v2c nor SNMPv3: configure v1v2c_enabled or v3_enabled as true")
	}

	return nil
}

// descriptionWrite adds the system name, location and contact.
func descriptionWrite(w *dsmsnmp.Write, config, _ snmpModel, cur dsmsnmp.Settings) error {
	name, location, contact := config.SystemName.ValueStringPointer(), config.Location.ValueStringPointer(), config.Contact.ValueStringPointer()

	if !w.Enabled {
		if kit.Differs(name, cur.SystemName) || kit.Differs(location, cur.Location) || kit.Differs(contact, cur.Contact) {
			return kit.Problemf("DSM keeps the SNMP system name, location and contact only while SNMP is on: configure enabled = true")
		}

		return nil
	}

	w.SystemName, w.Location, w.Contact = name, location, contact

	return nil
}

// communityWrite adds the community when its version changes, and when v1/v2c
// turns on while DSM holds none.
func communityWrite(w *dsmsnmp.Write, config, prior snmpModel, cur dsmsnmp.Settings) error {
	due := kit.SecretRotates(config.CommunityWOVersion, prior.CommunityWOVersion)

	if !w.V1V2CEnabled {
		return needsSwitch("v1v2c_enabled", map[string]bool{"community_wo": due})
	}

	if !due && (cur.V1V2COn() || cur.HasCommunity) {
		return nil
	}

	if config.CommunityWO.IsNull() {
		return kit.Problemf("DSM holds no SNMP community: set community_wo and community_wo_version to turn v1/v2c on")
	}

	w.Community = client.NewSecret(config.CommunityWO.ValueString())

	return nil
}

// v3Write adds the SNMPv3 user, protocol and password. The password is sent
// when its version changes and, when configured, whenever SNMPv3 turns on. It
// is asked for only while DSM holds no SNMPv3 user: DSM keeps the password with
// the user, and answers CodeInvalid if it holds none.
func v3Write(w *dsmsnmp.Write, config, prior snmpModel, cur dsmsnmp.Settings) error {
	user, protocol := config.V3Username.ValueStringPointer(), config.V3AuthProtocol.ValueStringPointer()
	due := kit.SecretRotates(config.V3AuthPasswordWOVersion, prior.V3AuthPasswordWOVersion)

	if !w.V3Enabled {
		return needsSwitch("v3_enabled", map[string]bool{
			"v3_username": kit.Differs(user, cur.V3User), "v3_auth_protocol": kit.Differs(protocol, cur.V3AuthProtocol), "v3_auth_password_wo": due,
			"v3_privacy_enabled":     kit.Differs(config.V3PrivacyEnabled.ValueBoolPointer(), cur.V3Privacy),
			"v3_privacy_protocol":    kit.Differs(config.V3PrivacyProtocol.ValueStringPointer(), cur.V3PrivacyType),
			"v3_privacy_password_wo": kit.SecretRotates(config.V3PrivacyPasswordWOVersion, prior.V3PrivacyPasswordWOVersion),
		})
	}

	w.V3User, w.V3AuthProtocol = user, protocol

	if !cur.V3On() {
		if config.V3AuthPasswordWO.IsNull() && (cur.V3User == nil || *cur.V3User == "") {
			return kit.Problemf("turning SNMPv3 on needs its password: set v3_auth_password_wo and v3_auth_password_wo_version")
		}

		// DSM wants the user and protocol with the password.
		if w.V3User == nil {
			w.V3User = cur.V3User
		}

		if w.V3AuthProtocol == nil {
			w.V3AuthProtocol = cur.V3AuthProtocol
		}

		if w.V3User == nil || *w.V3User == "" {
			return kit.Problemf("turning SNMPv3 on needs its user name: set v3_username")
		}

		due = !config.V3AuthPasswordWO.IsNull()
	}

	if due {
		w.V3AuthPassword = client.NewSecret(config.V3AuthPasswordWO.ValueString())
	}

	return nil
}

// privacyWrite adds the SNMPv3 encryption settings. The password is sent when
// its version changes and, when configured, whenever privacy turns on. Only a
// configuration that turns privacy on itself has to bring the password: with
// v3_privacy_enabled unset, DSM may turn on privacy it still holds, password
// included.
func privacyWrite(w *dsmsnmp.Write, config, prior snmpModel, cur dsmsnmp.Settings) error {
	if !w.V3Enabled {
		return nil
	}

	protocol := config.V3PrivacyProtocol.ValueStringPointer()
	due := kit.SecretRotates(config.V3PrivacyPasswordWOVersion, prior.V3PrivacyPasswordWOVersion)
	w.V3Privacy = config.V3PrivacyEnabled.ValueBoolPointer()

	if !boolOr(config.V3PrivacyEnabled, cur.V3Privacy) {
		return needsSwitch("v3_privacy_enabled", map[string]bool{
			"v3_privacy_protocol": kit.Differs(protocol, cur.V3PrivacyType), "v3_privacy_password_wo": due,
		})
	}

	w.V3PrivacyType = protocol

	if !cur.PrivacyOn() {
		if config.V3PrivacyPasswordWO.IsNull() && isTrue(config.V3PrivacyEnabled) {
			return kit.Problemf("turning SNMPv3 privacy on needs its password: set v3_privacy_password_wo and v3_privacy_password_wo_version")
		}

		due = !config.V3PrivacyPasswordWO.IsNull()
	}

	if !due {
		return nil
	}

	w.V3PrivacyPassword = client.NewSecret(config.V3PrivacyPasswordWO.ValueString())

	if w.V3PrivacyType == nil {
		w.V3PrivacyType = cur.V3PrivacyType
	}

	if w.V3PrivacyType == nil {
		return kit.Problemf("turning SNMPv3 privacy on needs its protocol: set v3_privacy_protocol")
	}

	return nil
}

// shows reports whether DSM shows every configured setting.
func shows(config snmpModel, s dsmsnmp.Settings) bool {
	return !kit.Differs(config.Enabled.ValueBoolPointer(), s.Enabled) &&
		!kit.Differs(config.V1V2CEnabled.ValueBoolPointer(), s.V1V2CEnabled) &&
		!kit.Differs(config.V3Enabled.ValueBoolPointer(), s.V3Enabled) &&
		!kit.Differs(config.V3Username.ValueStringPointer(), s.V3User) &&
		!kit.Differs(config.V3AuthProtocol.ValueStringPointer(), s.V3AuthProtocol) &&
		!kit.Differs(config.V3PrivacyEnabled.ValueBoolPointer(), s.V3Privacy) &&
		!kit.Differs(config.V3PrivacyProtocol.ValueStringPointer(), s.V3PrivacyType) &&
		!kit.Differs(config.SystemName.ValueStringPointer(), s.SystemName) &&
		!kit.Differs(config.Location.ValueStringPointer(), s.Location) &&
		!kit.Differs(config.Contact.ValueStringPointer(), s.Contact)
}

// addUnconfirmed reports secrets whose new version is not saved, because the
// write that carried them failed with err.
func addUnconfirmed(diags *diag.Diagnostics, names string, err error) {
	if client.OutcomeUnknown(err) {
		diags.AddError("SNMP secret not confirmed",
			"The write that carried "+names+" ended with an error that does not say whether DSM acted on it, and the provider does not "+
				"read secrets back, so it cannot tell whether DSM took the new value. The new version was not saved: the next apply sends it again.")

		return
	}

	diags.AddError("SNMP secret not changed",
		"DSM did not act on the write that carried "+names+", so it keeps the value it had. The new version was not saved: "+
			"the next apply sends it again.")
}

func (r *snmpResource) apply(ctx context.Context, config, prior snmpModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	var (
		sent     dsmsnmp.Write
		writeErr error
	)

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsnmp.Settings]{
		Kind:   "SNMP settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, group) },
		Read:   func(ctx context.Context) (dsmsnmp.Settings, error) { return dsmsnmp.Get(ctx, c) },
		Write: func(ctx context.Context, cur dsmsnmp.Settings) (bool, error) {
			w, changed, err := buildWrite(config, prior, cur)
			if err != nil || !changed {
				return false, err
			}

			sent, writeErr = w, dsmsnmp.Set(ctx, c, w)

			return true, writeErr
		},
		Shows: func(s dsmsnmp.Settings) bool {
			// Reading back cannot show a secret, so a write that carried one
			// and that DSM did not act on never took effect.
			if writeErr != nil && carriesSecret(sent) && !client.OutcomeUnknown(writeErr) {
				return false
			}

			return shows(config, s)
		},
	})
	if !ok {
		return
	}

	m := prior
	toState(&m, s)

	// The provider does not read secrets back, and the read-back may have
	// turned a failed write into a warning, so only a write that returned no
	// error confirms the secrets it carried.
	secrets := []struct {
		name          string
		carried       client.Secret
		config, prior types.Int64
		saved         *types.Int64
	}{
		{"community_wo", sent.Community, config.CommunityWOVersion, prior.CommunityWOVersion, &m.CommunityWOVersion},
		{"v3_auth_password_wo", sent.V3AuthPassword, config.V3AuthPasswordWOVersion, prior.V3AuthPasswordWOVersion, &m.V3AuthPasswordWOVersion},
		{"v3_privacy_password_wo", sent.V3PrivacyPassword, config.V3PrivacyPasswordWOVersion, prior.V3PrivacyPasswordWOVersion, &m.V3PrivacyPasswordWOVersion},
	}

	var unconfirmed []string

	for _, sec := range secrets {
		taken := !sec.carried.IsZero() && writeErr == nil
		*sec.saved = savedVersion(sec.config, sec.prior, taken)

		if kit.SecretRotates(sec.config, sec.prior) && !taken {
			unconfirmed = append(unconfirmed, sec.name)
		}
	}

	if len(unconfirmed) > 0 {
		addUnconfirmed(diags, strings.Join(unconfirmed, " and "), writeErr)
	}

	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, group, diags)
}

func (r *snmpResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config snmpModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	prior := snmpModel{CommunityWOVersion: types.Int64Null(), V3AuthPasswordWOVersion: types.Int64Null(), V3PrivacyPasswordWOVersion: types.Int64Null()}
	r.apply(ctx, config, prior, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *snmpResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var m snmpModel

	resp.Diagnostics.Append(req.State.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	s, err := dsmsnmp.Get(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM SNMP settings", err)
		return
	}

	toState(&m, s)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, group, &resp.Diagnostics)
}

func (r *snmpResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config, prior snmpModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, prior, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *snmpResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {}

func (r *snmpResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, group, req, resp)
}
