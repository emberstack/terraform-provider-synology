package snmp

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsnmp "github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
)

func ptr[T any](v T) *T { return &v }

// dsmSettings are DSM's settings with the switches given, and user as the
// SNMPv3 user it holds.
func dsmSettings(v1v2c, v3 bool, user string) dsmsnmp.Settings {
	s := dsmsnmp.Settings{Enabled: ptr(v1v2c || v3), V1V2CEnabled: &v1v2c, V3Enabled: &v3, V3User: &user, HasCommunity: v1v2c}
	if user != "" {
		s.V3AuthProtocol, s.V3Privacy = ptr("SHA"), ptr(false)
	}

	return s
}

func TestBuildWriteRefuses(t *testing.T) {
	t.Parallel()

	on, off, one := types.BoolValue(true), types.BoolValue(false), types.Int64Value(1)
	secret, text := types.StringValue("long-enough"), types.StringValue("x")

	for name, tc := range map[string]struct {
		config snmpModel
		cur    dsmsnmp.Settings
		want   string
	}{
		"last protocol off": {
			snmpModel{V1V2CEnabled: off}, dsmSettings(true, false, ""), "SNMP cannot be on with neither",
		},
		"protocol while SNMP is off": {
			snmpModel{V3Enabled: on}, dsmSettings(false, false, "monitor"), "SNMP is off in DSM",
		},
		"location while SNMP is off": {
			snmpModel{Location: text}, dsmSettings(false, false, ""), "only while SNMP is on",
		},
		"community while v1/v2c is off": {
			snmpModel{CommunityWO: text, CommunityWOVersion: one}, dsmSettings(false, true, "monitor"), "community_wo needs v1v2c_enabled = true",
		},
		"no community": {
			snmpModel{Enabled: on, V1V2CEnabled: on}, dsmSettings(false, false, ""), "DSM holds no SNMP community",
		},
		"user while SNMPv3 is off": {
			snmpModel{V3Username: text}, dsmSettings(true, false, ""), "v3_username needs v3_enabled = true",
		},
		"password while SNMPv3 is off": {
			snmpModel{V3AuthPasswordWO: secret, V3AuthPasswordWOVersion: one}, dsmSettings(true, false, "monitor"),
			"v3_auth_password_wo needs v3_enabled = true",
		},
		"privacy switch while SNMPv3 is off": {
			snmpModel{V3PrivacyEnabled: off}, dsmSettings(true, false, ""), "v3_privacy_enabled needs v3_enabled = true",
		},
		"SNMPv3 on without a password": {
			snmpModel{Enabled: on, V3Enabled: on, V3Username: text}, dsmSettings(false, false, ""), "turning SNMPv3 on needs its password",
		},
		"SNMPv3 on without a user": {
			snmpModel{Enabled: on, V3Enabled: on, V3AuthPasswordWO: secret, V3AuthPasswordWOVersion: one}, dsmSettings(false, false, ""),
			"turning SNMPv3 on needs its user name",
		},
		"privacy password while privacy is off": {
			snmpModel{V3PrivacyPasswordWO: secret, V3PrivacyPasswordWOVersion: one}, dsmSettings(false, true, "monitor"),
			"v3_privacy_password_wo needs v3_privacy_enabled = true",
		},
		"privacy on without a password": {
			snmpModel{V3PrivacyEnabled: on, V3PrivacyProtocol: types.StringValue("AES")}, dsmSettings(false, true, "monitor"),
			"turning SNMPv3 privacy on needs its password",
		},
		"privacy on without a protocol": {
			snmpModel{V3PrivacyEnabled: on, V3PrivacyPasswordWO: secret, V3PrivacyPasswordWOVersion: one}, dsmSettings(false, true, "monitor"),
			"turning SNMPv3 privacy on needs its protocol",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w, changed, err := buildWrite(tc.config, snmpModel{}, tc.cur)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("buildWrite = %+v, %v, %v; want an error with %q", w, changed, err, tc.want)
			}
		})
	}
}

func TestBuildWriteTurnsSNMPOff(t *testing.T) {
	t.Parallel()

	w, changed, err := buildWrite(snmpModel{Enabled: types.BoolValue(false)}, snmpModel{}, dsmSettings(true, true, "monitor"))
	if err != nil || !changed || w.Enabled || w.V1V2CEnabled || w.V3Enabled {
		t.Errorf("turning SNMP off writes %+v, %v, %v; want the three switches off", w, changed, err)
	}
}

// With v3_privacy_enabled unset, turning SNMPv3 on neither asks for a privacy
// password nor sends a privacy setting, also while DSM still shows privacy on.
func TestBuildWriteLeavesUnmanagedPrivacyAlone(t *testing.T) {
	t.Parallel()

	cur := dsmSettings(false, false, "monitor")
	cur.V3Privacy, cur.V3PrivacyType = ptr(true), ptr("AES")

	on := types.BoolValue(true)

	w, changed, err := buildWrite(snmpModel{Enabled: on, V3Enabled: on}, snmpModel{}, cur)
	if err != nil || !changed || !w.V3Enabled {
		t.Fatalf("turning SNMPv3 on = %+v, %v, %v", w, changed, err)
	}

	if w.V3Privacy != nil || w.V3PrivacyType != nil || !w.V3PrivacyPassword.IsZero() {
		t.Errorf("the write carries privacy settings: %+v", w)
	}
}

// A setting whose switch is off is fine while DSM shows it already, and a
// secret while its version stays.
func TestBuildWriteNothingDue(t *testing.T) {
	t.Parallel()

	one := types.Int64Value(1)
	config := snmpModel{
		V3Username: types.StringValue("monitor"), V3AuthPasswordWO: types.StringValue("long-enough"), V3AuthPasswordWOVersion: one,
	}

	w, changed, err := buildWrite(config, snmpModel{V3AuthPasswordWOVersion: one}, dsmSettings(false, false, "monitor"))
	if err != nil || changed {
		t.Errorf("buildWrite = %+v, %v, %v; want nothing to send", w, changed, err)
	}
}

func TestSavedVersion(t *testing.T) {
	t.Parallel()

	null, one, two := types.Int64Null(), types.Int64Value(1), types.Int64Value(2)

	for name, tc := range map[string]struct {
		config, prior types.Int64
		taken         bool
		want          types.Int64
	}{
		"new, taken":     {two, one, true, two},
		"new, not taken": {two, one, false, one},
		"first, taken":   {one, null, true, one},
		"first, refused": {one, null, false, null},
		"unchanged":      {one, one, false, one},
		"removed":        {null, one, false, null},
	} {
		if got := savedVersion(tc.config, tc.prior, tc.taken); !got.Equal(tc.want) {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}

func TestAddUnconfirmed(t *testing.T) {
	t.Parallel()

	for code, want := range map[int]string{dsmsnmp.CodeInvalid: "SNMP secret not changed", 117: "SNMP secret not confirmed"} {
		var diags diag.Diagnostics

		addUnconfirmed(&diags, "community_wo", &client.APIError{API: "SYNO.Core.SNMP", Method: "set", Version: 1, Code: code})

		if len(diags) != 1 || diags[0].Summary() != want || !strings.Contains(diags[0].Detail(), "community_wo") {
			t.Errorf("code %d: %v, want one error %q naming community_wo", code, diags, want)
		}
	}
}
