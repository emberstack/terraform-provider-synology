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

func setting(desc string) schema.BoolAttribute {
	return schema.BoolAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
}

func text(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
}

func secret(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Optional: true, WriteOnly: true, Sensitive: true}
}

func version(of string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Description: "Version of `" + of + "`. Change it to send the value again; the value is also sent when DSM needs it to turn its " +
			"protocol on. A new version is saved only when DSM answered the write that carried the value without an error, since DSM " +
			"never shows it; otherwise the next apply sends the value again.",
		Optional: true,
	}
}

func (r *snmpResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's SNMP agent (Control Panel > Terminal & SNMP > SNMP). Secrets are write-only: the v1/v2c community and " +
			"the SNMPv3 passwords never reach state, and DSM's copy of the community is never read into it. DSM keeps the system " +
			"name, location and contact only while SNMP is on, and the SNMPv3 settings only while SNMPv3 is on, so configuring them " +
			"needs `enabled` (and `v3_enabled`) set to true. " + kit.SettingsDescription(group),
		Attributes: map[string]schema.Attribute{
			"id":      kit.SettingsIDAttribute(group),
			"enabled": setting("Whether the SNMP agent runs. While true, SNMP v1/v2c or SNMPv3 must be on too."),
			"v1v2c_enabled": setting("Whether the agent answers SNMP v1 and v2c, authenticated by the community alone, sent in clear text. " +
				"DSM turns it off while SNMP is off, so true needs `enabled` true; " +
				"with `enabled` unset while DSM has SNMP off, the apply refuses it before writing."),
			"community_wo": secret("The v1/v2c read-only community, write-only: 1 to 64 letters, digits and the symbols " +
				"``~`!@#$%^&*()_-+=|/{[}];:<>,.?``. Needed when v1/v2c is turned on while DSM holds no community; afterwards sent " +
				"only when `community_wo_version` changes."),
			"community_wo_version": version("community_wo"),
			"v3_enabled": setting("Whether the agent answers SNMPv3. DSM turns it off while SNMP is off, so true needs `enabled` true; " +
				"with `enabled` unset while DSM has SNMP off, the apply refuses it before writing."),
			"v3_username":      text("The SNMPv3 user name: 1 to 64 characters from the same set as the community."),
			"v3_auth_protocol": text("The SNMPv3 authentication protocol: `MD5` or `SHA`."),
			"v3_auth_password_wo": secret("The SNMPv3 authentication password, write-only: 8 to 127 characters from the same set. " +
				"Needed when SNMPv3 is turned on; afterwards sent only when `v3_auth_password_wo_version` changes."),
			"v3_auth_password_wo_version": version("v3_auth_password_wo"),
			"v3_privacy_enabled":          setting("Whether SNMPv3 traffic is encrypted."),
			"v3_privacy_protocol":         text("The SNMPv3 encryption protocol: `DES` or `AES`."),
			"v3_privacy_password_wo": secret("The SNMPv3 encryption password, write-only: 8 to 127 characters from the same set. " +
				"Needed when privacy is turned on; afterwards sent only when `v3_privacy_password_wo_version` changes."),
			"v3_privacy_password_wo_version": version("v3_privacy_password_wo"),
			"system_name":                    text("The system name the agent reports, at most 255 characters."),
			"location":                       text("The location the agent reports, at most 255 characters."),
			"contact":                        text("The contact the agent reports, at most 255 characters."),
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

func known(v value) bool { return !v.IsNull() && !v.IsUnknown() }

func isFalse(v types.Bool) bool { return known(v) && !v.ValueBool() }

func notTrue(v types.Bool) bool { return !known(v) || !v.ValueBool() }

func isTrue(v types.Bool) bool { return known(v) && v.ValueBool() }

// ValidateConfig checks values, secrets with their versions, and that a
// setting DSM keeps only while its protocol is on comes with that protocol
// turned on.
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
		switch {
		case !p.secret.IsNull() && p.version.IsNull():
			d.AddAttributeError(path.Root(p.name+"_version"), "Missing "+p.name+"_version",
				"Set "+p.name+"_version together with "+p.name+", and change it whenever the value should be sent again.")
		case p.secret.IsNull() && known(p.version):
			d.AddAttributeError(path.Root(p.name+"_version"), p.name+"_version without "+p.name,
				p.name+"_version only means something together with "+p.name+".")
		}
	}

	checkText := func(v types.String, name string, minLen, maxLen int, set bool) {
		if !known(v) {
			return
		}

		s := v.ValueString()
		if n := len([]rune(s)); n < minLen || n > maxLen || (set && !charset.MatchString(s)) {
			what := fmt.Sprintf("%d to %d characters", minLen, maxLen)
			if set {
				what += " of letters, digits and the symbols DSM accepts (" + "~`!@#$%^&*()_-+=|/{[}];:<>,.?" + ")"
			}

			d.AddAttributeError(path.Root(name), "Invalid "+name, "DSM accepts "+what+".")
		}
	}

	checkText(m.CommunityWO, "community_wo", 1, 64, true)
	checkText(m.V3Username, "v3_username", 1, 64, true)
	checkText(m.V3AuthPasswordWO, "v3_auth_password_wo", 8, 127, true)
	checkText(m.V3PrivacyPasswordWO, "v3_privacy_password_wo", 8, 127, true)
	checkText(m.SystemName, "system_name", 0, 255, false)
	checkText(m.Location, "location", 0, 255, false)
	checkText(m.Contact, "contact", 0, 255, false)

	oneOf := func(v types.String, name string, values []string) {
		if known(v) && !slices.Contains(values, v.ValueString()) {
			d.AddAttributeError(path.Root(name), "Invalid "+name, "DSM accepts "+strings.Join(values, " or ")+".")
		}
	}

	oneOf(m.V3AuthProtocol, "v3_auth_protocol", dsmsnmp.AuthProtocols)
	oneOf(m.V3PrivacyProtocol, "v3_privacy_protocol", dsmsnmp.PrivacyProtocols)

	if known(m.Enabled) && m.Enabled.ValueBool() && isFalse(m.V1V2CEnabled) && isFalse(m.V3Enabled) {
		d.AddAttributeError(path.Root("enabled"), "SNMP needs a protocol", "With enabled = true, turn on v1v2c_enabled, v3_enabled or both.")
	}

	// DSM turns both protocols off with SNMP, so one configured on with SNMP
	// configured off could never show.
	if isFalse(m.Enabled) {
		for _, p := range []struct {
			v    types.Bool
			name string
		}{{m.V1V2CEnabled, "v1v2c_enabled"}, {m.V3Enabled, "v3_enabled"}} {
			if known(p.v) && p.v.ValueBool() {
				d.AddAttributeError(path.Root(p.name), p.name+" needs enabled = true",
					"DSM turns "+p.name+" off while SNMP is off, so configure enabled = true with it, or set it to false.")
			}
		}
	}

	needs := func(on types.Bool, onName string, attrs map[string]bool) {
		if on.IsUnknown() || !notTrue(on) {
			return
		}

		for _, name := range slices.Sorted(maps.Keys(attrs)) {
			if attrs[name] {
				d.AddAttributeError(path.Root(name), name+" needs "+onName+" = true",
					"DSM keeps "+name+" only while "+onName+" is true, so configure "+onName+" = true with it.")
			}
		}
	}

	needs(m.Enabled, "enabled", map[string]bool{
		"system_name": !m.SystemName.IsNull(), "location": !m.Location.IsNull(), "contact": !m.Contact.IsNull(),
	})
	needs(m.V1V2CEnabled, "v1v2c_enabled", map[string]bool{"community_wo": !m.CommunityWO.IsNull()})
	needs(m.V3Enabled, "v3_enabled", map[string]bool{
		"v3_username": !m.V3Username.IsNull(), "v3_auth_protocol": !m.V3AuthProtocol.IsNull(),
		"v3_auth_password_wo": !m.V3AuthPasswordWO.IsNull(), "v3_privacy_enabled": !m.V3PrivacyEnabled.IsNull(),
	})
	needs(m.V3PrivacyEnabled, "v3_privacy_enabled", map[string]bool{
		"v3_privacy_protocol": !m.V3PrivacyProtocol.IsNull(), "v3_privacy_password_wo": !m.V3PrivacyPasswordWO.IsNull(),
	})
}

// ModifyPlan plans what DSM does to the protocol switches the configuration
// leaves unset: turning SNMP off turns v1/v2c and SNMPv3 off too.
func (r *snmpResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}

	var config, plan snmpModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || !isFalse(plan.Enabled) {
		return
	}

	if config.V1V2CEnabled.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("v1v2c_enabled"), types.BoolValue(false))...)
	}

	if config.V3Enabled.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("v3_enabled"), types.BoolValue(false))...)
	}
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

func boolOr(v types.Bool, have *bool) bool {
	if known(v) {
		return v.ValueBool()
	}

	return have != nil && *have
}

func strPtr(v types.String) *string {
	if !known(v) {
		return nil
	}

	s := v.ValueString()

	return &s
}

func boolPtr(v types.Bool) *bool {
	if !known(v) {
		return nil
	}

	b := v.ValueBool()

	return &b
}

func differs(want, have *string) bool { return want != nil && (have == nil || *have != *want) }

func differsBool(want, have *bool) bool { return want != nil && (have == nil || *have != *want) }

// versionChanged reports whether the configured version of a secret differs
// from the one in state, so the secret is sent.
func versionChanged(config, state types.Int64) bool {
	return known(config) && (!known(state) || config.ValueInt64() != state.ValueInt64())
}

// plan builds the write that makes DSM show config, and false when nothing
// differs. The SNMPv3 password and the privacy password are sent when their
// versions change and when DSM needs them to turn SNMPv3 or privacy on; the
// community when its version changes and when v1/v2c is turned on while DSM
// holds none.
func plan(config, prior snmpModel, cur dsmsnmp.Settings) (dsmsnmp.Write, bool, error) {
	w := dsmsnmp.Write{
		Enabled:      boolOr(config.Enabled, cur.Enabled),
		V1V2CEnabled: boolOr(config.V1V2CEnabled, cur.V1V2CEnabled),
		V3Enabled:    boolOr(config.V3Enabled, cur.V3Enabled),
	}

	if w.Enabled && !w.V1V2CEnabled && !w.V3Enabled {
		return w, false, kit.Problemf("SNMP cannot be on with neither v1/v2c nor SNMPv3: configure v1v2c_enabled or v3_enabled as true")
	}

	if !w.Enabled && (isTrue(config.V1V2CEnabled) || isTrue(config.V3Enabled)) {
		return w, false, kit.Problemf("SNMP is off in DSM, which turns v1/v2c and SNMPv3 off with it: configure enabled = true to turn a protocol on")
	}

	if !w.Enabled && (differs(strPtr(config.SystemName), cur.SystemName) || differs(strPtr(config.Location), cur.Location) ||
		differs(strPtr(config.Contact), cur.Contact)) {
		return w, false, kit.Problemf("DSM keeps the SNMP system name, location and contact only while SNMP is on: configure enabled = true")
	}

	changed := w.Enabled != cur.On() || w.V1V2CEnabled != (cur.V1V2CEnabled != nil && *cur.V1V2CEnabled) ||
		w.V3Enabled != (cur.V3Enabled != nil && *cur.V3Enabled)

	v1v2On, v3On := w.Enabled && w.V1V2CEnabled, w.Enabled && w.V3Enabled

	if versionChanged(config.CommunityWOVersion, prior.CommunityWOVersion) || (v1v2On && !cur.V1V2COn() && !cur.HasCommunity) {
		if config.CommunityWO.IsNull() {
			return w, false, kit.Problemf("DSM holds no SNMP community: set community_wo and community_wo_version to turn v1/v2c on")
		}

		w.Community = client.NewSecret(config.CommunityWO.ValueString())
		changed = true
	}

	if v3On {
		w.V3User, w.V3AuthProtocol = strPtr(config.V3Username), strPtr(config.V3AuthProtocol)
		changed = changed || differs(w.V3User, cur.V3User) || differs(w.V3AuthProtocol, cur.V3AuthProtocol)

		turningOn := !cur.V3On()
		if versionChanged(config.V3AuthPasswordWOVersion, prior.V3AuthPasswordWOVersion) || turningOn {
			if config.V3AuthPasswordWO.IsNull() {
				return w, false, kit.Problemf("turning SNMPv3 on needs its password: set v3_auth_password_wo and v3_auth_password_wo_version")
			}

			w.V3AuthPassword = client.NewSecret(config.V3AuthPasswordWO.ValueString())
			changed = true
		}

		if turningOn {
			// DSM wants the user and protocol with the password.
			if w.V3User == nil {
				w.V3User = cur.V3User
			}

			if w.V3AuthProtocol == nil {
				w.V3AuthProtocol = cur.V3AuthProtocol
			}

			if w.V3User == nil || *w.V3User == "" {
				return w, false, kit.Problemf("turning SNMPv3 on needs its user name: set v3_username")
			}
		}

		w.V3Privacy = boolPtr(config.V3PrivacyEnabled)
		privacyOn := boolOr(config.V3PrivacyEnabled, cur.V3Privacy)
		changed = changed || differsBool(w.V3Privacy, cur.V3Privacy)

		if privacyOn {
			w.V3PrivacyType = strPtr(config.V3PrivacyProtocol)
			changed = changed || differs(w.V3PrivacyType, cur.V3PrivacyType)

			if versionChanged(config.V3PrivacyPasswordWOVersion, prior.V3PrivacyPasswordWOVersion) || !cur.PrivacyOn() {
				if config.V3PrivacyPasswordWO.IsNull() {
					return w, false, kit.Problemf("turning SNMPv3 privacy on needs its password: set v3_privacy_password_wo and v3_privacy_password_wo_version")
				}

				w.V3PrivacyPassword = client.NewSecret(config.V3PrivacyPasswordWO.ValueString())
				changed = true

				if w.V3PrivacyType == nil {
					w.V3PrivacyType = cur.V3PrivacyType
				}

				if w.V3PrivacyType == nil {
					return w, false, kit.Problemf("turning SNMPv3 privacy on needs its protocol: set v3_privacy_protocol")
				}
			}
		}
	}

	if w.Enabled {
		w.SystemName, w.Location, w.Contact = strPtr(config.SystemName), strPtr(config.Location), strPtr(config.Contact)
		changed = changed || differs(w.SystemName, cur.SystemName) || differs(w.Location, cur.Location) || differs(w.Contact, cur.Contact)
	}

	return w, changed, nil
}

// shows reports whether DSM shows every configured setting.
func shows(config snmpModel, s dsmsnmp.Settings) bool {
	switch {
	case differsBool(boolPtr(config.Enabled), s.Enabled), differsBool(boolPtr(config.V1V2CEnabled), s.V1V2CEnabled),
		differsBool(boolPtr(config.V3Enabled), s.V3Enabled):
		return false
	}

	if s.On() {
		if differs(strPtr(config.SystemName), s.SystemName) || differs(strPtr(config.Location), s.Location) || differs(strPtr(config.Contact), s.Contact) {
			return false
		}
	}

	if s.V3On() {
		if differs(strPtr(config.V3Username), s.V3User) || differs(strPtr(config.V3AuthProtocol), s.V3AuthProtocol) ||
			differsBool(boolPtr(config.V3PrivacyEnabled), s.V3Privacy) {
			return false
		}

		if s.PrivacyOn() && differs(strPtr(config.V3PrivacyProtocol), s.V3PrivacyType) {
			return false
		}
	}

	return true
}

func (r *snmpResource) apply(ctx context.Context, config, prior snmpModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	var (
		sent     dsmsnmp.Write
		wrote    bool
		writeErr error
	)

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmsnmp.Settings]{
		Kind:   "SNMP settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, group) },
		Read:   func(ctx context.Context) (dsmsnmp.Settings, error) { return dsmsnmp.Get(ctx, c) },
		Write: func(ctx context.Context, cur dsmsnmp.Settings) (bool, error) {
			w, changed, err := plan(config, prior, cur)
			if err != nil {
				kit.AddError(diags, "Planning the DSM SNMP settings", err)
				return false, nil
			}

			if !changed {
				return false, nil
			}

			sent, wrote = w, true
			writeErr = dsmsnmp.Set(ctx, c, w)

			return true, writeErr
		},
		Shows: func(s dsmsnmp.Settings) bool { return shows(config, s) },
	})
	if !ok {
		return
	}

	m := prior
	toState(&m, s)

	// A secret's new version enters state only when the write that carried
	// it returned no error: DSM never shows a secret, so reading DSM back
	// cannot confirm it, and the read-back may have turned a failed write into
	// a warning. Otherwise the prior version stays, so the next apply sends
	// the secret again.
	secrets := []struct {
		carried       bool
		name          string
		state, config *types.Int64
	}{
		{!sent.Community.IsZero(), "community_wo", &m.CommunityWOVersion, &config.CommunityWOVersion},
		{!sent.V3AuthPassword.IsZero(), "v3_auth_password_wo", &m.V3AuthPasswordWOVersion, &config.V3AuthPasswordWOVersion},
		{!sent.V3PrivacyPassword.IsZero(), "v3_privacy_password_wo", &m.V3PrivacyPasswordWOVersion, &config.V3PrivacyPasswordWOVersion},
	}

	var unconfirmed []string

	for _, sec := range secrets {
		switch {
		case wrote && sec.carried && writeErr != nil:
			unconfirmed = append(unconfirmed, sec.name)
		case wrote && sec.carried, !diags.HasError():
			*sec.state = *sec.config
		}
	}

	if len(unconfirmed) > 0 {
		diags.AddError("SNMP secret not confirmed",
			"DSM answered the write that carried "+strings.Join(unconfirmed, " and ")+" with an error, and DSM never shows a secret, so "+
				"the provider cannot tell whether DSM took it. Its new version was not saved: the next apply sends it again.")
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
