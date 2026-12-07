package speedlimit_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

const limitAddress = "synology_speed_limit.test"

// A user deleted and created again under the same name outside Terraform
// (new uid; DSM dropped the old limit) whose new account someone gave a
// disabled limit: the refresh forgets the old limit with a warning, and the
// plan shows creating it, not an in-place update of the new account's row.
func TestSpeedLimitReplacedPrincipal(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n"),
				Check:  resource.TestCheckResourceAttr(limitAddress, "principal_id", "1100"),
			},
			{
				PreConfig: func() {
					f.ReplaceUser("tfacc-u")
					f.SetSpeedLimit("local_user", "tfacc-u", "FTP", "disabled", 5, 5)
				},
				Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(limitAddress, plancheck.ResourceActionCreate),
				}},
				Check: dsmLimit(f, "local_user", "tfacc-u", "FTP", "upload_limit_1", 100),
			},
		},
	})
}

// A group deleted and created again under the same name outside Terraform:
// the new group holds no limit (DSM drops the old one's with the group), so
// the create the plan shows succeeds, bound to the new gid. The limit is
// enabled because create passes over a disabled one.
func TestSpeedLimitReplacedGroup(t *testing.T) {
	t.Parallel()

	f := limitFake(t)
	body := "  policy = \"enabled\"\n  upload_kbps = 100\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: limitConfig(f, "group", "tfacc-g", "FTP", body),
				Check:  resource.TestCheckResourceAttr(limitAddress, "principal_id", "65600"),
			},
			{
				PreConfig: func() { f.ReplaceGroup("tfacc-g") },
				Config:    limitConfig(f, "group", "tfacc-g", "FTP", body),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(limitAddress, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimit(f, "local_group", "tfacc-g", "FTP", "policy", "enabled"),
					dsmLimit(f, "local_group", "tfacc-g", "FTP", "upload_limit_1", 100),
					resource.TestCheckResourceAttr(limitAddress, "principal_id", "65537"),
				),
			},
		},
	})
}

// A replaced group whose new incarnation someone gave an enabled limit: the
// create that follows refuses to take it over.
func TestSpeedLimitReplacedGroupHasLimit(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n")},
			{
				PreConfig: func() {
					f.ReplaceGroup("tfacc-g")
					f.SetSpeedLimit("local_group", "tfacc-g", "FTP", "enabled", 7, 7)
				},
				Config:      limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n"),
				ExpectError: regexp.MustCompile(`Speed limit already set`),
			},
		},
	})

	if got := f.SpeedLimit("local_group", "tfacc-g", "FTP")["upload_limit_1"]; got != int64(7) {
		t.Fatalf("the new group's limit is %v, want 7", got)
	}
}

// A principal replaced between the plan and the apply: the apply refuses
// instead of giving the new account the limit planned for the old one.
func TestSpeedLimitReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n")},
			{
				// The plan reads the user list once, the apply again.
				PreConfig:   func() { f.ReplaceUserOnRead(2, "tfacc-u") },
				Config:      limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 200\n"),
				ExpectError: regexp.MustCompile(`(?s)User was replaced outside Terraform.*terraform plan again`),
				Check:       dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "notexist"),
			},
		},
	})

	if got := f.SpeedLimit("local_user", "tfacc-u", "FTP")["policy"]; got != "notexist" {
		t.Fatalf("the new user's limit policy is %v, want notexist", got)
	}
}

// Destroying the limit of a principal replaced since the refresh leaves the
// new principal's limit alone: DSM dropped the one Terraform managed.
func TestSpeedLimitDestroyAfterReplacement(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n")},
			{
				// The refresh reads the user list and the limits once; the
				// destroy reads them again, after someone replaced the user
				// and gave the new one a limit.
				PreConfig: func() {
					f.ReplaceUserOnRead(2, "tfacc-u")
					f.SetSpeedLimitOnRead(2, "local_user", "tfacc-u", "FTP", "enabled", 7, 7)
				},
				Config: acctest.FakeConfig(f, ``),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "enabled"),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "upload_limit_1", 7),
				),
			},
		},
	})
}

// File Station takes no limit from 1 to 9 KB/s; DSM's own dialog refuses
// them, so the plan does.
func TestSpeedLimitFileStationMinimum(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      limitConfig(f, "user", "tfacc-u", "FileStation", "  policy = \"enabled\"\n  upload_kbps = 9\n"),
				ExpectError: regexp.MustCompile(`File Station limit is 0 \(no limit\) or at least 10`),
			},
			{
				Config:      limitConfig(f, "user", "tfacc-u", "FileStation", "  policy = \"scheduled\"\n  custom_download_kbps = 1\n"),
				ExpectError: regexp.MustCompile(`File Station limit is 0 \(no limit\) or at least 10`),
			},
			{
				// FTP takes them.
				Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 9\n"),
				Check:  dsmLimit(f, "local_user", "tfacc-u", "FTP", "upload_limit_1", 9),
			},
			{
				Config: limitConfig(f, "user", "tfacc-u", "FileStation", "  policy = \"enabled\"\n  upload_kbps = 10\n"),
				Check:  dsmLimit(f, "local_user", "tfacc-u", "FileStation", "upload_limit_1", 10),
			},
		},
	})
}
