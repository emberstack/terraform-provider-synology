package snmp_test

import (
	"context"
	"crypto/rand"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// everythingOn is SNMP on over both protocols, with user as the SNMPv3 user.
func everythingOn(user string) snmp.Write {
	private := true

	return snmp.Write{
		Enabled: true, V1V2CEnabled: true, Community: client.NewSecret(rand.Text()),
		V3Enabled: true, V3User: &user, V3AuthProtocol: str("SHA"), V3AuthPassword: client.NewSecret(rand.Text()),
		V3Privacy: &private, V3PrivacyType: str("AES"), V3PrivacyPassword: client.NewSecret(rand.Text()),
		SystemName: str("nas"), Location: str("rack 1"),
	}
}

// SNMPSnapshot turns off the SNMP a killed run left, which it knows by the
// SNMPv3 user, and gives the test and its restore that state as the baseline.
func TestSNMPSnapshotLeftover(t *testing.T) {
	t.Parallel()

	for name, killedWhileOn := range map[string]bool{"on": true, "off with the user kept": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			c, _ := dsmtest.FakeClient(t, dsmfake.New(t))

			if err := snmp.Set(ctx, c, everythingOn(dsmtest.Prefix+"snmp")); err != nil {
				t.Fatal(err)
			}

			if !killedWhileOn {
				if err := snmp.Set(ctx, c, snmp.Write{}); err != nil {
					t.Fatal(err)
				}
			}

			clean := func(t *testing.T, when string) {
				t.Helper()

				if s, err := snmp.Get(ctx, c); err != nil || s.On() || s.HasCommunity || dsmtest.Str(s.V3User) != "" ||
					dsmtest.Str(s.SystemName) != "nas" || dsmtest.Str(s.Location) != "rack 1" {
					t.Errorf("%s = %+v, %v; want SNMP off with no user and no community, and the descriptive fields as found", when, s, err)
				}
			}

			ran := false

			t.Run("snapshot", func(t *testing.T) {
				acctest.SNMPSnapshot(t, c)

				ran = true

				clean(t, "after the snapshot")

				// What a test changes, for the restore to undo.
				w := everythingOn(dsmtest.Prefix + "snmp")
				w.Location = str(dsmtest.Prefix + "lab")

				if err := snmp.Set(ctx, c, w); err != nil {
					t.Error(err)
				}
			})

			if !ran {
				t.Fatal("the snapshot stopped the test on a killed run's leftover")
			}

			clean(t, "after the restore")
		})
	}
}

// SNMPSnapshot skips the test, and writes nothing, when DSM holds an SNMPv3
// user or a community of its own, whether SNMP is on or off.
func TestSNMPSnapshotForeign(t *testing.T) {
	t.Parallel()

	community := snmp.Write{Enabled: true, V1V2CEnabled: true, Community: client.NewSecret(rand.Text())}

	for name, tc := range map[string]struct {
		held snmp.Write
		off  bool
	}{
		"SNMPv3 on":              {held: everythingOn("monitor")},
		"v1/v2c on":              {held: community},
		"off, user kept":         {held: everythingOn("monitor"), off: true},
		"off, community kept":    {held: community, off: true},
		"on, prefix not leading": {held: everythingOn("my-" + dsmtest.Prefix + "snmp")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			f := dsmfake.New(t)
			c, _ := dsmtest.FakeClient(t, f)

			if err := snmp.Set(ctx, c, tc.held); err != nil {
				t.Fatal(err)
			}

			if tc.off {
				if err := snmp.Set(ctx, c, snmp.Write{}); err != nil {
					t.Fatal(err)
				}
			}

			sets, skipped := f.Calls("SYNO.Core.SNMP.set"), false

			t.Run("snapshot", func(t *testing.T) {
				defer func() { skipped = t.Skipped() }()

				acctest.SNMPSnapshot(t, c)
			})

			if !skipped {
				t.Error("the snapshot let the test change an SNMP it cannot restore")
			}

			if n := f.Calls("SYNO.Core.SNMP.set") - sets; n != 0 {
				t.Errorf("%d sets reached DSM, want none", n)
			}
		})
	}
}
