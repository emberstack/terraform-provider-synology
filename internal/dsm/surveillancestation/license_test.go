package surveillancestation_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestSurveillanceStationLicenseWriteGuard sends, with the write guard on,
// both licence writes, which it must always refuse, and checks that neither
// reached DSM and that no refusal shows the key.
func TestSurveillanceStationLicenseWriteGuard(t *testing.T) {
	t.Parallel()

	const key = "TESTKEY0000000000003"

	f := dsmfake.New(t)
	f.IssueLicenseKey(key, 4)
	id := f.AddLicense("TESTKEY0000000000004", 8)

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		WritePrefix:        dsmtest.Prefix,
		WriteSettings:      true,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(context.Background()) })

	ctx := context.Background()

	// A read registers nothing with the guard.
	if _, err := surveillancestation.ListLicenses(ctx, c); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		method string
		send   func() error
	}{
		{"SYNO.SurveillanceStation.License.AddKey", func() error { return surveillancestation.AddLicense(ctx, c, key) }},
		{"SYNO.SurveillanceStation.License.DeleteKey", func() error { return surveillancestation.DeleteLicense(ctx, c, id) }},
	} {
		err := tc.send()
		if err == nil || !strings.Contains(err.Error(), "write guard") {
			t.Errorf("%s: err = %v, want a write guard refusal", tc.method, err)
		}

		if err != nil && strings.Contains(err.Error(), "TESTKEY") {
			t.Errorf("%s: the refusal shows a key: %v", tc.method, err)
		}

		if n := f.Calls(tc.method); n != 0 {
			t.Errorf("%s reached DSM %d times", tc.method, n)
		}
	}

	// The verification sends the key to Synology: the guard decides first.
	if n := f.Calls("SYNO.SurveillanceStation.License.VerifyKey"); n != 0 {
		t.Errorf("VerifyKey reached DSM %d times under the write guard", n)
	}
}

// TestSurveillanceStationLicenseList reads the licences as Load lists them:
// none without a key, then the entry of the licences the model comes with
// first, and the keys.
func TestSurveillanceStationLicenseList(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)

	all, err := surveillancestation.ListLicenses(context.Background(), c)
	if err != nil || len(all) != 0 {
		t.Fatalf("licences without a key = %+v, %v; want none", all, err)
	}

	id := f.AddLicense("TESTKEY0000000000005", 4)

	all, err = surveillancestation.ListLicenses(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	if len(all) != 2 || !all[0].Default() || all[1].ID != id || all[1].Quota != 4 || all[1].InstalledAt == nil || all[1].ExpiresAt != nil {
		t.Fatalf("licences = %+v", all)
	}

	if l, found := surveillancestation.LicenseWithKey(all, "testkey0000000000005"); !found || l.ID != id {
		t.Fatalf("LicenseWithKey ignoring case = %+v, %v", l, found)
	}
}
