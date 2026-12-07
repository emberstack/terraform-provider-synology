package speedlimit_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmspeedlimit "github.com/emberstack/terraform-provider-synology/internal/dsm/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The tests limit FTP only: it is off on the test DSM, so a limit there slows
// no transfer, and File Station limits would slow the suite's own uploads.

func accLimitConfig(prefix, password, userLimit, groupLimit string) string {
	return fmt.Sprintf(`
provider "synology" {}

resource "synology_user" "u" {
  name                = "%[1]s-u"
  password_wo         = %[2]q
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_group" "g" {
  name                = "%[1]s-g"
  deletion_protection = false
}

resource "synology_speed_limit" "user" {
  principal_type = "user"
  name           = synology_user.u.name
  service        = "FTP"
%[3]s
}

resource "synology_speed_limit" "group" {
  principal_type = "group"
  name           = synology_group.g.name
  service        = "FTP"
%[4]s
}
`, prefix, password, userLimit, groupLimit)
}

func dsmLimitLive(c *client.Client, owner, name string, want dsmspeedlimit.Limit) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, found, err := dsmspeedlimit.Find(context.Background(), c, owner, name, "FTP")
		if err != nil || !found {
			return fmt.Errorf("reading the FTP limit of %s: %v, found %v", name, err, found)
		}

		want.Name, want.OwnerType, want.Protocol = name, owner, "FTP"
		if want.Schedule == "" {
			want.Schedule = dsmspeedlimit.DefaultSchedule
		}

		if got != want {
			return fmt.Errorf("DSM FTP limit of %s = %+v, want %+v", name, got, want)
		}

		return nil
	}
}

// TestAccSpeedLimit limits a tfacc- user and group on FTP, schedules the
// group's limit, imports both, and checks that destroy turns them off.
func TestAccSpeedLimit(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)
	prefix := acctest.Prefix + token
	user, group := prefix+"-u", prefix+"-g"
	schedule := strings.Repeat("12", 84)

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	password := "Tf#9" + hex.EncodeToString(b)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accLimitConfig(prefix, password, "  policy = \"enabled\"\n  upload_kbps = 100\n  download_kbps = 200", "  policy = \"enabled\"\n  upload_kbps = 50"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimitLive(c, dsmspeedlimit.OwnerUser, user, dsmspeedlimit.Limit{Policy: "enabled", Upload: 100, Download: 200}),
					dsmLimitLive(c, dsmspeedlimit.OwnerGroup, group, dsmspeedlimit.Limit{Policy: "enabled", Upload: 50}),
				),
			},
			{
				Config: accLimitConfig(prefix, password, "  policy = \"enabled\"\n  upload_kbps = 100\n  download_kbps = 200",
					"  policy = \"scheduled\"\n  upload_kbps = 10\n  download_kbps = 20\n  custom_upload_kbps = 30\n  custom_download_kbps = 40\n  schedule = \""+schedule+"\""),
				Check: dsmLimitLive(c, dsmspeedlimit.OwnerGroup, group,
					dsmspeedlimit.Limit{Policy: "scheduled", Upload: 10, Download: 20, CustomUpload: 30, CustomDownload: 40, Schedule: schedule}),
			},
			{
				ResourceName:      "synology_speed_limit.group",
				ImportState:       true,
				ImportStateId:     "group:" + group + ":FTP",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_speed_limit.user",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Destroying the limits turns them off.
				Config: strings.Split(accLimitConfig(prefix, password, "", ""), `resource "synology_speed_limit" "user"`)[0],
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmLimitLive(c, dsmspeedlimit.OwnerUser, user, dsmspeedlimit.Limit{Policy: "disabled"}),
					dsmLimitLive(c, dsmspeedlimit.OwnerGroup, group, dsmspeedlimit.Limit{Policy: "disabled"}),
				),
			},
		},
	})
}

// TestAccSpeedLimitService turns FTP's speed-limit switch on and schedules
// it, a setting DSM keeps once, and restores it afterwards.
func TestAccSpeedLimitService(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (dsmspeedlimit.Service, error) {
			return dsmspeedlimit.ProtocolGet(ctx, c, "FTP")
		},
		func(ctx context.Context, s dsmspeedlimit.Service) error {
			return dsmspeedlimit.ProtocolSet(ctx, c, "FTP", s)
		})

	schedule := strings.Repeat("0", 84) + strings.Repeat("1", 84)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig(`
resource "synology_speed_limit_service" "ftp" {
  service = "FTP"
  policy  = "enabled"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_speed_limit_service.ftp", "policy", "enabled"),
					resource.TestCheckResourceAttrSet("synology_speed_limit_service.ftp", "schedule"),
				),
			},
			{
				Config: acctest.LiveConfig(`
resource "synology_speed_limit_service" "ftp" {
  service  = "FTP"
  policy   = "scheduled"
  schedule = "` + schedule + `"
}
`),
				Check: func(*terraform.State) error {
					s, err := dsmspeedlimit.ProtocolGet(context.Background(), c, "FTP")
					if err != nil || s.Policy != "scheduled" || s.Schedule != schedule {
						return fmt.Errorf("DSM FTP switch = %+v, %v", s, err)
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
		},
	})
}
