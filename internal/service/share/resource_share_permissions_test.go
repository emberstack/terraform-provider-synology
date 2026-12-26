package share_test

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

// sharePermissionsFake is a fake DSM with one share, two users and two groups, where
// administrators already has read_write on the share.
func sharePermissionsFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}
	f.Users = []map[string]any{
		{"name": "tfacc-u1", "uid": 1101, "description": "", "email": "", "expired": "normal"},
		{"name": "tfacc-u2", "uid": 1102, "description": "", "email": "", "expired": "normal"},
	}
	f.Groups = []map[string]any{
		{"name": "administrators", "gid": 101, "description": ""},
		{"name": "tfacc-g", "gid": 65600, "description": ""},
	}
	f.SetPermission("tfacc-s", "local_group", "administrators", "read_write")

	return f
}

func sharePermissionsConfig(f *dsmfake.Fake, users, groups string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_share_permissions" "test" {
  share  = "tfacc-s"
  users  = {%s}
  groups = {%s}
}
`, users, groups))
}

func sharePermissionIs(f *dsmfake.Fake, kind, name, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Permission("tfacc-s", kind, name); got != want {
			return fmt.Errorf("DSM has %s %s = %q, want %q", kind, name, got, want)
		}

		return nil
	}
}

func TestSharePermissionsLifecycle(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	var before int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy forgets the permissions: DSM keeps them.
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			sharePermissionIs(f, "local_user", "tfacc-u1", "deny"),
			sharePermissionIs(f, "local_user", "tfacc-u2", "read_write"),
		),
		Steps: []resource.TestStep{
			{
				Config: sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write", "tfacc-g" = "read_write"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share_permissions.test", "id", "tfacc-s"),
					resource.TestCheckResourceAttr("synology_share_permissions.test", "share_uuid", "uuid-s"),
					resource.TestCheckResourceAttr("synology_share_permissions.test", "users.tfacc-u1", "read_only"),
					resource.TestCheckResourceAttr("synology_share_permissions.test", "groups.tfacc-g", "read_write"),
					sharePermissionIs(f, "local_user", "tfacc-u1", "read_only"),
					sharePermissionIs(f, "local_group", "tfacc-g", "read_write"),
					func(*terraform.State) error {
						before = len(f.PermissionWrites())
						return nil
					},
				),
			},
			{
				// Lowers tfacc-u1, removes tfacc-g, grants tfacc-u2: the two
				// restrictive changes must land before the grant.
				Config: sharePermissionsConfig(f, `"tfacc-u1" = "deny", "tfacc-u2" = "read_write"`, `administrators = "read_write"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					sharePermissionIs(f, "local_user", "tfacc-u1", "deny"),
					sharePermissionIs(f, "local_user", "tfacc-u2", "read_write"),
					sharePermissionIs(f, "local_group", "tfacc-g", ""),
					sharePermissionIs(f, "local_group", "administrators", "read_write"),
					func(*terraform.State) error {
						got := f.PermissionWrites()[before:]
						want := []string{"local_user:tfacc-u1=deny", "local_group:tfacc-g=", "local_user:tfacc-u2=read_write"}
						if !slices.Equal(got, want) {
							return fmt.Errorf("writes = %v, want %v", got, want)
						}
						return nil
					},
				),
			},
			{
				Config:   sharePermissionsConfig(f, `"tfacc-u1" = "deny", "tfacc-u2" = "read_write"`, `administrators = "read_write"`),
				PlanOnly: true,
			},
			{
				ResourceName:      "synology_share_permissions.test",
				ImportState:       true,
				ImportStateId:     "tfacc-s",
				ImportStateVerify: true,
			},
			{
				Config:          sharePermissionsConfig(f, `"tfacc-u1" = "deny", "tfacc-u2" = "read_write"`, `administrators = "read_write"`),
				ResourceName:    "synology_share_permissions.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// Creating never removes or lowers a permission the share already has: the
// plan could not show it.
func TestSharePermissionsCreateRefusesHiddenChanges(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)
	f.SetPermission("tfacc-s", "local_user", "tfacc-u1", "read_write")
	f.SetPermission("tfacc-s", "local_user", "tfacc-u2", "read_only")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`),
			ExpectError: regexp.MustCompile(
				`(?s)local_user\s+tfacc-u1:\s+read_write\s+->\s+read_only.*local_user\s+tfacc-u2:\s+read_only\s+->\s+none.*import`),
		}},
	})

	if f.Calls("SYNO.Core.Share.Permission.set") != 0 {
		t.Fatal("a permission write was sent")
	}
}

func TestSharePermissionsAdministrators(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: sharePermissionsConfig(f, ``, `administrators = "read_write"`)},
			{
				// A lower level is an update the plan shows.
				Config: sharePermissionsConfig(f, ``, `administrators = "read_only"`),
				Check:  sharePermissionIs(f, "local_group", "administrators", "read_only"),
			},
		},
	})
}

func TestSharePermissionsValidation(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      sharePermissionsConfig(f, `"tfacc-u1" = "write"`, `administrators = "read_write"`),
				ExpectError: regexp.MustCompile(`Invalid permission`),
			},
			{
				Config:      sharePermissionsConfig(f, `"nobody" = "read_only"`, `administrators = "read_write"`),
				ExpectError: regexp.MustCompile(`No such principal`),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_share_permissions" "test" {
  share  = "tfacc-nothere"
  groups = { administrators = "read_write" }
}
`),
				ExpectError: regexp.MustCompile(`No such shared folder`),
			},
		},
	})

	if f.Calls("SYNO.Core.Share.Permission.set") != 0 {
		t.Fatal("a permission write was sent")
	}
}

// While its shared folder is unavailable, the permissions stay in state and
// plans change nothing; once the folder is back, it reads as before.
func TestSharePermissionsHeldWhileShareIsUnavailable(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	config := sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`)

	var saved map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { saved = f.RemoveShare("tfacc-s") },
				Config:    config,
				PlanOnly:  true,
			},
			{
				PreConfig: func() { f.AddShare(saved) },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})
}

// A shared folder recreated under the same name takes the permissions with
// it: they leave state with a warning, and the next apply creates them on the new
// folder.
func TestSharePermissionsFollowARecreatedShare(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	config := sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { f.ReplaceShare("tfacc-s") },
				Config:    config,
				Check: func(s *terraform.State) error {
					got := s.RootModule().Resources["synology_share_permissions.test"].Primary.Attributes["share_uuid"]
					if want := f.Share("tfacc-s")["uuid"]; got != want {
						return fmt.Errorf("share_uuid = %s, want the new folder's %v", got, want)
					}

					return nil
				},
			},
		},
	})
}

// When Terraform itself recreates the shared folder, the permissions follow it
// on the next apply.
func TestSharePermissionsFollowAShareTerraformRecreates(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Users = append(f.Users, map[string]any{"name": "tfacc-u1", "uid": 1101, "description": "", "email": "", "expired": "normal"})

	config := acctest.FakeConfig(f, `
resource "synology_share" "s" {
  name                = "tfacc-s"
  volume              = "/volume1"
  deletion_protection = false
}

resource "synology_share_permissions" "test" {
  share  = synology_share.s.name
  users  = { "tfacc-u1" = "read_only" }
  groups = { administrators = "read_write" }
}
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// The shared folder disappears; Terraform creates it again,
				// and the permissions on the old one leave state.
				PreConfig:          func() { f.RemoveShare("tfacc-s") },
				Config:             config,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  sharePermissionIs(f, "local_user", "tfacc-u1", "read_only"),
			},
		},
	})
}

// A write DSM refuses leaves state following DSM, so the next plan shows what
// is still to do.
func TestSharePermissionsFailedWriteFollowsDSM(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	config := sharePermissionsConfig(f, `"tfacc-u1" = "read_write"`, `administrators = "read_write"`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: sharePermissionsConfig(f, ``, `administrators = "read_write"`)},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Core.Share.Permission.set", 105) },
				Config:      config,
				ExpectError: regexp.MustCompile(`Writing shared folder permissions`),
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  sharePermissionIs(f, "local_user", "tfacc-u1", "read_write"),
			},
		},
	})
}

// A custom permission cannot be expressed by the three access levels, so the
// provider refuses to manage the folder rather than overwrite it.
func TestSharePermissionsCustomIsRefused(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)
	f.SetCustomPermission("tfacc-s", "local_user", "tfacc-u2")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`),
			ExpectError: regexp.MustCompile(`(?s)tfacc-u2.*custom\s+permission`),
		}},
	})

	if f.Calls("SYNO.Core.Share.Permission.set") != 0 {
		t.Fatal("a permission write was sent over a custom permission")
	}
}

// Permissions DSM acknowledges but never shows are an error that says so, not
// a provider bug.
func TestSharePermissionsAcceptedButNotShown(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.IgnoreOnce("SYNO.Core.Share.Permission.set") },
			Config:      sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`),
			ExpectError: regexp.MustCompile(`(?s)DSM accepted the permission changes, but shared folder "tfacc-s" did\s+not\s+show\s+them`),
		}},
	})
}

// A permission write DSM answered with an error, but applied, is a warning:
// the apply succeeds and state follows DSM.
func TestSharePermissionsWriteThatTookEffectWarns(t *testing.T) {
	t.Parallel()

	f := sharePermissionsFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.Share.Permission.set", 100) },
			Config:    sharePermissionsConfig(f, `"tfacc-u1" = "read_write"`, `administrators = "read_write"`),
			Check: resource.ComposeTestCheckFunc(
				sharePermissionIs(f, "local_user", "tfacc-u1", "read_write"),
				resource.TestCheckResourceAttr("synology_share_permissions.test", "users.tfacc-u1", "read_write"),
			),
		}},
	})
}

// DSM changing between the plan and the apply stops an update before it writes:
// other permissions on the folder, or another folder of the same name, or none.
func TestSharePermissionsChangedAfterThePlan(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		change func(*dsmfake.Fake)
		want   string
	}{
		"permissions": {func(f *dsmfake.Fake) { f.SetPermission("tfacc-s", "local_user", "tfacc-u2", "deny") }, `Permissions changed after the plan`},
		"replaced":    {func(f *dsmfake.Fake) { f.ReplaceShare("tfacc-s") }, `Shared folder is gone or was replaced`},
		"gone":        {func(f *dsmfake.Fake) { f.RemoveShare("tfacc-s") }, `Shared folder is gone or was replaced`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := sharePermissionsFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: sharePermissionsConfig(f, `"tfacc-u1" = "read_only"`, `administrators = "read_write"`)},
					{
						Config: sharePermissionsConfig(f, `"tfacc-u1" = "read_write"`, `administrators = "read_write"`),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { c.change(f) })},
						},
						ExpectError: regexp.MustCompile(c.want),
					},
				},
			})

			if got := f.Permission("tfacc-s", "local_user", "tfacc-u1"); got != "read_only" {
				t.Errorf("DSM has tfacc-u1 = %q; the refused update wrote it", got)
			}
		})
	}
}
