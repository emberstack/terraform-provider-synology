package speedlimit_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func limitFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Users = append(f.Users,
		map[string]any{"name": "tfacc-u", "uid": 1100, "description": "", "email": "", "expired": "normal"},
		map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65600, "description": ""})

	return f
}

func limitConfig(f *dsmfake.Fake, typ, name, service, body string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_speed_limit" "test" {
  principal_type = %q
  name           = %q
  service        = %q
%s
}
`, typ, name, service, body))
}

func dsmLimit(f *dsmfake.Fake, owner, name, service, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.SpeedLimit(owner, name, service)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s of %s %s = %v, want %v", key, name, service, got, want)
		}

		return nil
	}
}

func TestSpeedLimitLifecycle(t *testing.T) {
	t.Parallel()

	f := limitFake(t)
	schedule := strings.Repeat("12", 84)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy turns the limit off; DSM keeps a disabled row.
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "disabled"),
			dsmLimit(f, "local_user", "tfacc-u", "FTP", "upload_limit_1", 0),
		),
		Steps: []resource.TestStep{
			{
				Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 100\n  download_kbps = 200"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_speed_limit.test", "id", "user:tfacc-u:FTP"),
					resource.TestCheckResourceAttr("synology_speed_limit.test", "custom_upload_kbps", "0"),
					resource.TestCheckResourceAttr("synology_speed_limit.test", "schedule", strings.Repeat("1", 168)),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "enabled"),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "download_limit_1", 200),
				),
			},
			{
				Config: limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"scheduled\"\n  upload_kbps = 10\n  custom_upload_kbps = 30\n  schedule = \""+schedule+"\""),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "scheduled"),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "upload_limit_2", 30),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "download_limit_1", 0),
					dsmLimit(f, "local_user", "tfacc-u", "FTP", "schedule_plan", schedule),
				),
			},
			{
				ResourceName:      "synology_speed_limit.test",
				ImportState:       true,
				ImportStateId:     "user:tfacc-u:FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_speed_limit.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// A change made in DSM shows and is put back.
				PreConfig: func() { f.SetSpeedLimit("local_user", "tfacc-u", "FTP", "enabled", 1, 2) },
				Config:    limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"scheduled\"\n  upload_kbps = 10\n  custom_upload_kbps = 30\n  schedule = \""+schedule+"\""),
				Check:     dsmLimit(f, "local_user", "tfacc-u", "FTP", "policy", "scheduled"),
			},
		},
	})
}

// A limit is stored while the service's switch is off, with a warning; the
// switch resource turns it on and leaves it on when destroyed.
func TestSpeedLimitService(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if policy, _ := f.SpeedLimitService("FTP"); policy != "enabled" {
				return fmt.Errorf("destroy changed the FTP switch to %s", policy)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 5") + `
resource "synology_speed_limit_service" "ftp" {
  service = "FTP"
  policy  = "enabled"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimit(f, "local_group", "tfacc-g", "FTP", "upload_limit_1", 5),
					resource.TestCheckResourceAttr("synology_speed_limit_service.ftp", "id", "FTP"),
					resource.TestCheckResourceAttr("synology_speed_limit_service.ftp", "schedule", strings.Repeat("1", 168)),
					func(*terraform.State) error {
						if policy, _ := f.SpeedLimitService("FTP"); policy != "enabled" {
							return fmt.Errorf("FTP switch = %s", policy)
						}
						return nil
					},
				),
			},
			{
				// An unset schedule is not managed.
				PreConfig: func() {},
				Config: limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 5") + `
resource "synology_speed_limit_service" "ftp" {
  service  = "FTP"
  policy   = "scheduled"
  schedule = "` + strings.Repeat("0", 168) + `"
}
`,
				Check: func(*terraform.State) error {
					if policy, schedule := f.SpeedLimitService("FTP"); policy != "scheduled" || schedule != strings.Repeat("0", 168) {
						return fmt.Errorf("FTP switch = %s %s", policy, schedule)
					}
					return nil
				},
			},
			{
				ResourceName:      "synology_speed_limit_service.ftp",
				ImportState:       true,
				ImportStateId:     "FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_speed_limit_service.ftp",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 5") + `
resource "synology_speed_limit_service" "ftp" {
  service = "FTP"
  policy  = "enabled"
}
`,
			},
		},
	})
}

func TestSpeedLimitServiceInvalidImportID(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        acctest.FakeConfig(f, "resource \"synology_speed_limit_service\" \"x\" {\n  service = \"FTP\"\n}\n"),
			ResourceName:  "synology_speed_limit_service.x",
			ImportState:   true,
			ImportStateId: "SMB",
			ExpectError:   regexp.MustCompile(`Invalid import ID`),
		}},
	})
}

func TestSpeedLimitCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := limitFake(t)
	f.SetSpeedLimit("local_user", "tfacc-u", "FTP", "enabled", 7, 7)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = 1"),
			ExpectError: regexp.MustCompile(`(?s)already has an? enabled FTP limit.*import`),
		}},
	})

	if f.Calls("SYNO.Core.BandwidthControl.set") != 0 {
		t.Fatal("a set was sent for a principal with a limit")
	}
}

// A disabled limit applies nothing, so creating over it is allowed.
func TestSpeedLimitCreateOverDisabled(t *testing.T) {
	t.Parallel()

	f := limitFake(t)
	f.SetSpeedLimit("local_user", "tfacc-u", "NetworkBackup", "disabled", 7, 7)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: limitConfig(f, "user", "tfacc-u", "NetworkBackup", "  policy = \"enabled\"\n  upload_kbps = 1"),
			Check:  dsmLimit(f, "local_user", "tfacc-u", "NetworkBackup", "upload_limit_1", 1),
		}},
	})
}

func TestSpeedLimitRefusals(t *testing.T) {
	t.Parallel()

	f := limitFake(t)
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-mine", "gid": 65601, "description": ""})
	f.SetMembers("tfacc-mine", f.Username)

	cases := []struct {
		config string
		want   string
	}{
		{limitConfig(f, "user", f.Username, "FTP", `  policy = "enabled"`), `The provider's own account is never limited`},
		{limitConfig(f, "group", "tfacc-mine", "FileStation", `  policy = "enabled"`), `The provider's own account is never limited`},
		{limitConfig(f, "user", "tfacc-u", "SMB", `  policy = "enabled"`), `Invalid service`},
		{limitConfig(f, "users", "tfacc-u", "FTP", `  policy = "enabled"`), `Invalid principal_type`},
		{limitConfig(f, "user", "tfacc-u", "FTP", `  policy = "notexist"`), `Invalid policy`},
		{limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  upload_kbps = -1"), `Invalid upload_kbps`},
		{limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"enabled\"\n  download_kbps = 1000000000"), `Invalid download_kbps`},
		{limitConfig(f, "user", "tfacc-u", "FTP", "  policy = \"scheduled\"\n  schedule = \"123\""), `Invalid schedule`},
		{limitConfig(f, "user", "tfacc-nobody", "FTP", `  policy = "enabled"`), `No such user`},
	}

	steps := make([]resource.TestStep, 0, len(cases)+1)
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: tc.config, ExpectError: regexp.MustCompile(tc.want)})
	}

	// FTP limits on a group the provider's account is in are allowed.
	steps = append(steps, resource.TestStep{Config: limitConfig(f, "group", "tfacc-mine", "FTP", `  policy = "enabled"`)})

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})
}

// A principal DSM does not have is refused before anything is sent; DSM
// itself would answer success with a false result (the contract covers it).
func TestSpeedLimitMissingPrincipal(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.RemoveUser("tfacc-u") },
			Config:      limitConfig(f, "user", "tfacc-u", "FTP", `  policy = "enabled"`),
			ExpectError: regexp.MustCompile(`No such user`),
		}},
	})
}

// A principal deleted outside Terraform takes its limits along.
func TestSpeedLimitPrincipalDeleted(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: limitConfig(f, "user", "tfacc-u", "FTP", `  policy = "enabled"`)},
			{
				PreConfig:          func() { f.RemoveUser("tfacc-u") },
				Config:             limitConfig(f, "user", "tfacc-u", "FTP", `  policy = "enabled"`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: acctest.FakeConfig(f, ``)},
		},
	})
}
