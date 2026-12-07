package systeminfo_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/systeminfo"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.System info answers the provider: every field it
// reports is there, and the version reads as a release. It asserts no value
// but the release, which the test DSM must run, and prints none.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	info, err := systeminfo.Read(context.Background(), c)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	for name, field := range map[string]*string{"model": info.Model, "firmware_ver": info.Firmware, "serial": info.Serial, "time_zone": info.TimeZone} {
		if field == nil || *field == "" {
			t.Errorf("DSM reported no %s", name)
		}
	}

	if info.Version == nil || info.Build == nil || info.Update == nil {
		t.Fatalf("firmware_ver %q does not read as DSM <version>-<build> [Update <n>]", dsmtest.Str(info.Firmware))
	}

	if !info.Tested() {
		t.Errorf("DSM runs %s; the test DSM must run the tested release", dsmtest.Str(info.Firmware))
	}
}

func TestSystemInfoContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.System.info.")
}

// TestAccSystemInfoContract reads DSM and changes nothing, so it needs no
// write opt-in.
func TestAccSystemInfoContract(t *testing.T) {
	acctest.PreCheck(t)

	contract(t, acctest.Client(t))
}

// TestTestedRelease ties the tested release to the pinned fixtures.
func TestTestedRelease(t *testing.T) {
	t.Parallel()

	if got := fmt.Sprintf("%s-%du%d", systeminfo.TestedVersion, systeminfo.TestedBuild, systeminfo.TestedUpdate); got != dsmtest.Version {
		t.Fatalf("the tested release is %s, the pinned fixtures are %s", got, dsmtest.Version)
	}
}

func TestParseFirmware(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in            string
		version       string
		build, update int64
		ok, tested    bool
	}{
		{in: "DSM 7.4.1-90080 Update 2", version: "7.4.1", build: 90080, update: 2, ok: true, tested: true},
		{in: "DSM 7.4.1-90080", version: "7.4.1", build: 90080, ok: true},
		{in: "DSM 7.4.1-90080 Update 3", version: "7.4.1", build: 90080, update: 3, ok: true},
		{in: "DSM 7.2-64570 Update 1", version: "7.2", build: 64570, update: 1, ok: true},
		{in: "DSM 7.4.1-90081 Update 2", version: "7.4.1", build: 90081, update: 2, ok: true},
		{in: "7.4.1-90080 Update 2"},
		{in: "DSM 7.4.1-90080 Update"},
		{in: " DSM 7.4.1-90080 Update 2\n", version: "7.4.1", build: 90080, update: 2, ok: true, tested: true},
		{in: "SRM 1.3.1-9346 Update 9"},
		{in: ""},
	}

	for _, tc := range cases {
		version, build, update, ok := systeminfo.ParseFirmware(tc.in)
		if ok != tc.ok || version != tc.version || build != tc.build || update != tc.update {
			t.Errorf("ParseFirmware(%q) = %q, %d, %d, %v; want %q, %d, %d, %v", tc.in, version, build, update, ok, tc.version, tc.build, tc.update, tc.ok)
		}

		info := systeminfo.Info{Firmware: &tc.in}
		if ok {
			info.Version, info.Build, info.Update = &version, &build, &update
		}

		if info.Tested() != tc.tested {
			t.Errorf("%q: Tested() = %v, want %v", tc.in, info.Tested(), tc.tested)
		}
	}
}
