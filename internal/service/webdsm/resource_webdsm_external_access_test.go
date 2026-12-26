package webdsm_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const addr = "synology_webdsm_external_access.test"

func config(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "resource \"synology_webdsm_external_access\" \"test\" {\n"+body+"}\n")
}

func spaced(s string) *regexp.Regexp {
	return regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(s), " ", `\s+`))
}

func dsmHas(f *dsmfake.Fake, want map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.ExternalAccess(); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM external access = %v, want %v", got, want)
		}

		return nil
	}
}

func TestExternalAccessLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	set := map[string]any{"hostname": "tfacc-nas.example.com", "http_port": 15000, "https_port": 15001}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy leaves DSM as it is.
		CheckDestroy: dsmHas(f, map[string]any{"hostname": "tfacc-nas.example.com"}),
		Steps: []resource.TestStep{
			{
				Config: config(f, "  hostname = \"tfacc-nas.example.com\"\n  http_port = 15000\n  https_port = 15001\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", "dsm_external_access"),
					resource.TestCheckResourceAttr(addr, "https_port", "15001"),
					dsmHas(f, set),
				),
			},
			{
				// The ports are unmanaged once unset; a change in DSM shows.
				PreConfig: func() { f.SetExternalAccess("tfacc-nas.example.com", 16000, 15001) },
				Config:    config(f, "  hostname = \"tfacc-nas.example.com\"\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(addr, "http_port", "16000"),
			},
			{
				// 0 clears a port: DSM leaves it out.
				Config: config(f, "  http_port = 0\n  https_port = 0\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "http_port", "0"),
					resource.TestCheckResourceAttr(addr, "hostname", "tfacc-nas.example.com"),
					dsmHas(f, map[string]any{"hostname": "tfacc-nas.example.com"}),
				),
			},
			{ResourceName: addr, ImportState: true, ImportStateId: "dsm_external_access", ImportStateVerify: true},
			{ResourceName: addr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
		},
	})

	if n := f.Calls("SYNO.Core.Web.DSM.External.set"); n != 2 {
		t.Errorf("%d set calls, want 2", n)
	}
}

func TestExternalAccessValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ body, want string }{
		"equal ports":   {"  http_port = 15000\n  https_port = 15000\n", "DSM refuses the same port for HTTP and HTTPS (3511)."},
		"port range":    {"  https_port = 70000\n", "https_port must be 1-65535, or 0 to clear it."},
		"invalid host":  {"  hostname = \"not a host\"\n", "Set hostname to a host name or IP address"},
		"too long host": {"  hostname = \"" + strings.Repeat("a", 256) + "\"\n", "Set hostname to a host name or IP address"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: config(f, tc.body), PlanOnly: true, ExpectError: spaced(tc.want)}},
			})
		})
	}
}

// With the write guard on, the external address is a settings write, and a
// host name must carry the prefix.
func TestExternalAccessWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, "SYNOLOGY_ACC_WRITE_PREFIX", "tfacc-", "SYNOLOGY_ACC_WRITE_SETTINGS", "1")),
		Steps: []resource.TestStep{{
			Config:      config(f, "  hostname = \"nas.example.com\"\n"),
			ExpectError: spaced(`target "nas.example.com" does not start with "tfacc-"`),
		}},
	})

	if n := f.Calls("SYNO.Core.Web.DSM.External.set"); n != 0 {
		t.Errorf("%d set calls; the guard must refuse before sending", n)
	}
}
