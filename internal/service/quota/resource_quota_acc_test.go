package quota_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func accQuotaConfig(share, volume, usr, grp string, userLimit, groupLimit int) string {
	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
}

resource "synology_quota_user" "test" {
  user     = %q
  share    = synology_share.test.name
  limit_mb = %d
}

resource "synology_quota_group" "test" {
  group    = %q
  share    = synology_share.test.name
  limit_mb = %d
}

data "synology_quota_user" "test" {
  user       = %q
  depends_on = [synology_quota_user.test]
}

data "synology_quota_group" "test" {
  group      = %q
  depends_on = [synology_quota_group.test]
}
`, share, volume, usr, userLimit, grp, groupLimit, usr, grp))
}

func dsmQuotaIs(c *client.Client, kind dsmquota.Kind, name, share string, want int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		row, found, err := dsmquota.Find(context.Background(), c, kind, name, share)
		if err != nil || !found || *row.LimitMB != want {
			return fmt.Errorf("%s %s on %s: %+v, found %v, %v; want %d MB", kind, name, share, row, found, err, want)
		}

		return nil
	}
}

// TestAccQuota sets a tfacc- user's and group's quotas on a tfacc- shared
// folder, changes, imports and removes them.
func TestAccQuota(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users, acctest.Groups)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	share, usr, grp := acctest.Prefix+token, acctest.Prefix+token+"-u", acctest.Prefix+token+"-g"

	if err := dsmuser.Create(ctx, c, usr, dsmuser.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := dsmgroup.Create(ctx, c, grp, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: accQuotaConfig(share, volume, usr, grp, 1024, 512),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmQuotaIs(c, dsmquota.User, usr, share, 1024),
					dsmQuotaIs(c, dsmquota.Group, grp, share, 512),
					resource.TestCheckResourceAttr("synology_quota_user.test", "id", usr+":"+share),
					resource.TestCheckResourceAttrPair("synology_quota_user.test", "share_uuid", "synology_share.test", "uuid"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_quota_user.test", "quotas.*",
						map[string]string{"share": share, "limit_mb": "1024", "volume": volume, "quota_status": "v2"}),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_quota_group.test", "quotas.*",
						map[string]string{"share": share, "limit_mb": "512"}),
				),
			},
			{
				Config: accQuotaConfig(share, volume, usr, grp, 2048, 256),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmQuotaIs(c, dsmquota.User, usr, share, 2048),
					dsmQuotaIs(c, dsmquota.Group, grp, share, 256),
				),
			},
			{
				ResourceName:      "synology_quota_user.test",
				ImportState:       true,
				ImportStateId:     usr + ":" + share,
				ImportStateVerify: true,
			},
			{
				Config:          accQuotaConfig(share, volume, usr, grp, 2048, 256),
				ResourceName:    "synology_quota_group.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Removing the quota resources sets DSM back to no quota.
				Config: acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  deletion_protection = false
}
`, share, volume)),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmQuotaIs(c, dsmquota.User, usr, share, 0),
					dsmQuotaIs(c, dsmquota.Group, grp, share, 0),
				),
			},
		},
	})
}
