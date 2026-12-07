package share_test

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// accSharePermissionsFixture creates an empty tfacc- shared folder, a tfacc-
// user and a tfacc- group outside Terraform. The sweeps remove them.
func accSharePermissionsFixture(t *testing.T, c *client.Client, token, volume string) (share, user, group string) {
	t.Helper()

	ctx := context.Background()
	share, user, group = acctest.Prefix+token, acctest.Prefix+token+"-u", acctest.Prefix+token+"-g"

	if err := dsmshare.Create(ctx, c, share, dsmshare.Settings{Volume: volume, RecycleBin: true}); err != nil {
		t.Fatalf("create %s: %v", share, err)
	}

	if err := dsmuser.Create(ctx, c, user, client.NewSecret("Tf#"+acctest.Token(t)+acctest.Token(t)), "", ""); err != nil {
		t.Fatalf("create %s: %v", user, err)
	}

	if err := dsmgroup.Create(ctx, c, group, ""); err != nil {
		t.Fatalf("create %s: %v", group, err)
	}

	return share, user, group
}

// hclMap renders a policy as an HCL map body.
func hclMap(p dsmshare.Grants) string {
	parts := make([]string, 0, len(p))
	for _, n := range p.Names() {
		parts = append(parts, fmt.Sprintf("%q = %q", n, p[n]))
	}

	return strings.Join(parts, ", ")
}

// TestAccSharePermissions runs the synology_share_permissions lifecycle on a
// tfacc- shared folder with a tfacc- user and group. The folder's starting
// permissions are read first and kept in the configuration, so the test only
// ever changes the tfacc- entries.
func TestAccSharePermissions(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users, acctest.Groups)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	share, user, group := accSharePermissionsFixture(t, c, token, volume)

	start, err := dsmshare.ReadPermissions(ctx, c, share)
	if err != nil {
		t.Fatalf("reading the starting permissions: %v", err)
	}

	baseUsers, baseGroups := start.Explicit(dsmshare.LocalUser), start.Explicit(dsmshare.LocalGroup)
	if _, ok := baseGroups["administrators"]; !ok {
		baseGroups["administrators"] = dsmshare.AccessReadWrite
	}

	config := func(userAccess, groupAccess string) string {
		users, groups := maps.Clone(baseUsers), maps.Clone(baseGroups)
		if userAccess != "" {
			users[user] = userAccess
		}

		if groupAccess != "" {
			groups[group] = groupAccess
		}

		return fmt.Sprintf("provider \"synology\" {}\n\nresource \"synology_share_permissions\" \"test\" {\n  share  = %q\n  users  = {%s}\n  groups = {%s}\n}\n",
			share, hclMap(users), hclMap(groups))
	}

	onDSM := func(wantUser, wantGroup string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			snap, err := dsmshare.ReadPermissions(ctx, c, share)
			if err != nil {
				return err
			}

			if got := snap.Explicit(dsmshare.LocalUser)[user]; got != wantUser {
				return fmt.Errorf("DSM has %s = %q, want %q", user, got, wantUser)
			}

			if got := snap.Explicit(dsmshare.LocalGroup)[group]; got != wantGroup {
				return fmt.Errorf("DSM has %s = %q, want %q", group, got, wantGroup)
			}

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(dsmshare.AccessReadOnly, dsmshare.AccessReadWrite),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("synology_share_permissions.test", "share_uuid"),
					onDSM(dsmshare.AccessReadOnly, dsmshare.AccessReadWrite),
				),
			},
			{
				Config: config(dsmshare.AccessDeny, ""),
				Check:  onDSM(dsmshare.AccessDeny, dsmshare.AccessNone),
			},
			{
				ResourceName:      "synology_share_permissions.test",
				ImportState:       true,
				ImportStateId:     share,
				ImportStateVerify: true,
			},
			{
				Config:          config(dsmshare.AccessDeny, ""),
				ResourceName:    "synology_share_permissions.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}
