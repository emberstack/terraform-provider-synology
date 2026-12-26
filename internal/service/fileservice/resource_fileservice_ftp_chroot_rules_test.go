package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func chrootHolds(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.FTPChrootRules(); !slices.Equal(got, want) {
			return fmt.Errorf("DSM's chroot rules are %v, want %v", got, want)
		}

		return nil
	}
}

func TestFileServiceFTPChrootRulesLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             chrootHolds(f, "group:users:/tfacc-ftp", "user:tfacc-u:/home"),
		Steps: []resource.TestStep{
			{
				Config: config(f, typ, "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					chrootHolds(f, "user:tfacc-u:/home"),
					resource.TestCheckResourceAttr(typ+".test", "rules.0.user", "tfacc-u"),
				),
			},
			{ResourceName: typ + ".test", ImportState: true, ImportStateId: "ftp_chroot_rules", ImportStateVerify: true},
			{
				// Order matters: the new rule goes first.
				Config: config(f, typ, "  rules = [{ group = \"users\", root = \"tfacc-ftp\" }, { user = \"tfacc-u\", root = \"home\" }]\n"),
				Check:  chrootHolds(f, "group:users:/tfacc-ftp", "user:tfacc-u:/home"),
			},
			{
				Config: config(f, typ, "  rules = [{ group = \"users\", root = \"tfacc-ftp\" }, { user = \"tfacc-u\", root = \"home\" }]\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// A refused create saves nothing, so the import the message asks for works,
// and its plan shows the removal.
func TestFileServiceFTPChrootRulesImportAfterRefusedCreate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddFTPChrootRule("group", "users", "/home")

	const typ = "synology_fileservice_ftp_chroot_rules"

	body := "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, typ, body),
				ExpectError: regexp.MustCompile(`import\s+the\s+resource\s+with\s+the\s+ID\s+ftp_chroot_rules`),
			},
			{
				PreConfig: func() {
					if err := chrootHolds(f, "group:users:/home")(nil); err != nil {
						t.Error(err)
					}
				},
				Config: config(f, typ, body) + "\nimport {\n  to = " + typ + ".test\n  id = \"ftp_chroot_rules\"\n}\n",
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(typ+".test", plancheck.ResourceActionUpdate)},
				},
				Check: chrootHolds(f, "user:tfacc-u:/home"),
			},
		},
	})
}

// A rule the provider cannot read fails the read: shown as an empty list, it
// would be removed by the next write without any plan showing it.
func TestFileServiceFTPChrootRulesUnreadable(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddFTPChrootRule("other", "tfacc-x", "/home")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n"),
			ExpectError: regexp.MustCompile(`neither\s+a\s+user\s+nor\s+a\s+group`),
		}},
	})

	if n := f.Calls(apiFTPChroot + ".save"); n != 0 {
		t.Errorf("%d saves; rules the provider cannot read are never written over", n)
	}
}

// An authoritative list applied from a plan made before someone added an
// entry in DSM: the apply refuses instead of dropping an entry no plan
// showed. Plan reads the list once, apply again, so the change lands at the
// second read.
func TestFileServiceFTPChrootRulesAddedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }, { user = \"tfacc-b\", root = \"tfacc-ftp\" }]\n"),
				Check:  chrootHolds(f, "user:tfacc-a:/tfacc-ftp", "user:tfacc-b:/tfacc-ftp"),
			},
			{
				PreConfig:   func() { f.AddFTPChrootRuleOnRead(2, "user", "tfacc-c", "/tfacc-ftp") },
				Config:      config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				ExpectError: regexp.MustCompile(`(?s)FTP chroot rules \(rules\) changed after the plan.*terraform\s+plan\s+again`),
			},
			{
				// The next plan shows the rule and removes it.
				Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				Check:  chrootHolds(f, "user:tfacc-a:/tfacc-ftp"),
			},
		},
	})
}

// The failed apply above wrote nothing: the rule added after the plan is
// still in DSM when the apply stops.
func TestFileServiceFTPChrootRulesAddedAfterPlanKept(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }, { user = \"tfacc-b\", root = \"tfacc-ftp\" }]\n")},
			{
				PreConfig:   func() { f.AddFTPChrootRuleOnRead(2, "user", "tfacc-c", "/tfacc-ftp") },
				Config:      config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				ExpectError: regexp.MustCompile(`changed after the plan`),
			},
		},
	})

	want := []string{"user:tfacc-a:/tfacc-ftp", "user:tfacc-b:/tfacc-ftp", "user:tfacc-c:/tfacc-ftp"}
	if got := f.FTPChrootRules(); !slices.Equal(got, want) {
		t.Fatalf("DSM's chroot rules are %v, want %v", got, want)
	}
}
