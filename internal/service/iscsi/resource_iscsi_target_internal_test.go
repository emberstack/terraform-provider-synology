package iscsi

import (
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmiscsi "github.com/emberstack/terraform-provider-synology/internal/dsm/iscsi"
)

// chapModel is a target with a CHAP user and password, and mutual ones when
// mutual is set. A nil password is not configured.
func chapModel(version int64, mutual bool, password *string) iscsiTargetResourceModel {
	m := iscsiTargetResourceModel{
		CHAPUser:              types.StringValue("u"),
		CHAPPasswordWO:        types.StringPointerValue(password),
		CHAPPasswordWOVersion: types.Int64Value(version),
	}

	if mutual {
		m.MutualCHAPUser = types.StringValue("m")
		m.MutualCHAPPasswordWO = types.StringPointerValue(password)
		m.MutualCHAPPasswordWOVersion = types.Int64Value(version)
	}

	return m
}

// A password goes out when its user is turned on, whatever the version, and
// when its version changes; never otherwise.
func TestCHAPFromSendsPasswords(t *testing.T) {
	t.Parallel()

	word := "Tfacc-chap-01"

	// CHAP turned off in DSM: Read drops the users and keeps the versions.
	turnedOff := chapModel(1, true, nil)
	turnedOff.CHAPUser, turnedOff.MutualCHAPUser = types.StringNull(), types.StringNull()

	for name, tc := range map[string]struct {
		plan, state    iscsiTargetResourceModel
		authType       int64
		chap, mutually bool
	}{
		"no CHAP":                        {plan: iscsiTargetResourceModel{}, state: chapModel(1, false, nil), authType: dsmiscsi.AuthNone},
		"create":                         {plan: chapModel(1, false, &word), authType: dsmiscsi.AuthCHAP, chap: true},
		"create with mutual CHAP":        {plan: chapModel(1, true, &word), authType: dsmiscsi.AuthMutualCHAP, chap: true, mutually: true},
		"nothing changed":                {plan: chapModel(1, true, &word), state: chapModel(1, true, nil), authType: dsmiscsi.AuthMutualCHAP},
		"new versions":                   {plan: chapModel(2, true, &word), state: chapModel(1, true, nil), authType: dsmiscsi.AuthMutualCHAP, chap: true, mutually: true},
		"mutual CHAP turned on":          {plan: chapModel(1, true, &word), state: chapModel(1, false, nil), authType: dsmiscsi.AuthMutualCHAP, mutually: true},
		"turned off in DSM, old version": {plan: chapModel(1, true, &word), state: turnedOff, authType: dsmiscsi.AuthMutualCHAP, chap: true, mutually: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// The configuration holds what the plan does, and the passwords.
			auth := chapFrom(tc.plan, tc.plan, tc.state)

			if auth.AuthType != tc.authType || auth.Password.IsZero() == tc.chap || auth.MutualPassword.IsZero() == tc.mutually {
				t.Errorf("auth_type %d, sends the CHAP password %v, the mutual one %v; want %d, %v, %v",
					auth.AuthType, !auth.Password.IsZero(), !auth.MutualPassword.IsZero(), tc.authType, tc.chap, tc.mutually)
			}
		})
	}
}

// ModifyPlan refuses a user turned on without a password before Create and
// Update can, so only this test reaches the rule as they apply it.
func TestRequirePasswords(t *testing.T) {
	t.Parallel()

	word := "Tfacc-chap-01"

	unknown := chapModel(1, false, nil)
	unknown.CHAPPasswordWO = types.StringUnknown()

	for name, tc := range map[string]struct {
		plan, state iscsiTargetResourceModel
		refused     int
	}{
		"no CHAP":                    {},
		"password configured":        {plan: chapModel(1, true, &word)},
		"password not known yet":     {plan: unknown},
		"none configured":            {plan: chapModel(1, true, nil), refused: 2},
		"mutual CHAP without its":    {plan: chapModel(1, true, nil), state: chapModel(1, false, nil), refused: 1},
		"already on, none is needed": {plan: chapModel(1, true, nil), state: chapModel(1, true, nil)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var diags diag.Diagnostics

			ok := requirePasswords(tc.plan, tc.plan, tc.state, &diags)
			if ok != (tc.refused == 0) || diags.ErrorsCount() != tc.refused {
				t.Errorf("requirePasswords = %v with %d errors; want %d", ok, diags.ErrorsCount(), tc.refused)
			}
		})
	}
}

// Only LUNs DSM still lists count when a mapping is compared with the one the
// plan was made against.
func TestSameLUNsIgnoresDeletedOnes(t *testing.T) {
	t.Parallel()

	listed := []string{"a", "b"}

	for name, tc := range map[string]struct {
		current, before []string
		want            bool
	}{
		"both empty":                       {want: true},
		"equal":                            {current: []string{"a", "b"}, before: []string{"a", "b"}, want: true},
		"deleted, DSM dropped it":          {current: []string{"a"}, before: []string{"a", "gone"}, want: true},
		"deleted, DSM still maps it":       {current: []string{"a", "gone"}, before: []string{"a", "gone"}, want: true},
		"mapped since":                     {current: []string{"a", "b"}, before: []string{"a"}},
		"unmapped since, still listed":     {current: []string{"a"}, before: []string{"a", "b"}},
		"another took a deleted LUN's use": {current: []string{"b"}, before: []string{"gone"}},
	} {
		current, before := slices.Clone(tc.current), slices.Clone(tc.before)

		if got := sameLUNs(current, before, listed); got != tc.want {
			t.Errorf("%s: sameLUNs = %v, want %v", name, got, tc.want)
		}

		if !slices.Equal(current, tc.current) || !slices.Equal(before, tc.before) {
			t.Errorf("%s: sameLUNs changed its arguments", name)
		}
	}
}
