package speedlimit_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The switch resource turns a service's limits on, schedules them, and leaves
// the switch as it is when destroyed.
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
				// The schedule left unset now is not managed: DSM keeps it.
				Config: limitConfig(f, "group", "tfacc-g", "FTP", "  policy = \"enabled\"\n  upload_kbps = 5") + `
resource "synology_speed_limit_service" "ftp" {
  service = "FTP"
  policy  = "enabled"
}
`,
				Check: resource.TestCheckResourceAttr("synology_speed_limit_service.ftp", "schedule", strings.Repeat("0", 168)),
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

func TestSpeedLimitServiceRefusals(t *testing.T) {
	t.Parallel()

	f := limitFake(t)

	cases := []struct {
		body string
		want string
	}{
		{"  service = \"SMB\"\n  policy = \"enabled\"", `Invalid service`},
		{"  service = \"FTP\"\n  policy = \"notexist\"", `Invalid policy`},
		{"  service = \"FTP\"\n  policy = \"scheduled\"\n  schedule = \"123\"", `Invalid schedule`},
	}

	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{
			Config:      acctest.FakeConfig(f, "resource \"synology_speed_limit_service\" \"x\" {\n"+tc.body+"\n}\n"),
			ExpectError: regexp.MustCompile(tc.want),
		})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if f.Calls("SYNO.Core.BandwidthControl.Protocol.set") != 0 {
		t.Fatal("a set was sent for a refused configuration")
	}
}
