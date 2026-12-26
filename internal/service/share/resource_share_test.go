package share_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func shareConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_share\" \"test\" {\n  volume = \"/volume1\"\n"+body+"\n}\n")
}

func shareGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.Share(name) != nil {
			return fmt.Errorf("shared folder %s still exists", name)
		}

		return nil
	}
}

func shareExists(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.Share(name) == nil {
			return fmt.Errorf("shared folder %s is gone", name)
		}

		return nil
	}
}

func TestShareLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-s"),
		Steps: []resource.TestStep{
			{
				Config: shareConfig(f, `
  name                = "tfacc-s"
  description         = "first"
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "id", "tfacc-s"),
					resource.TestCheckResourceAttr("synology_share.test", "volume", "/volume1"),
					resource.TestCheckResourceAttr("synology_share.test", "description", "first"),
					resource.TestCheckResourceAttr("synology_share.test", "hidden", "false"),
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "recycle_bin_admin_only", "false"),
					resource.TestCheckResourceAttrSet("synology_share.test", "uuid"),
				),
			},
			{
				Config: shareConfig(f, `
  name                = "tfacc-s"
  hidden              = true
  recycle_bin         = false
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "description", ""),
					func(*terraform.State) error {
						sh := f.Share("tfacc-s")
						if sh["desc"] != "" || sh["hidden"] != true || sh["enable_recycle_bin"] != false {
							return fmt.Errorf("DSM holds %v", sh)
						}
						return nil
					},
				),
			},
			{
				ResourceName:            "synology_share.test",
				ImportState:             true,
				ImportStateId:           "tfacc-s",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				// Imported shared folders are protected, so this imports
				// without changes.
				Config: shareConfig(f, `
  name        = "tfacc-s"
  hidden      = true
  recycle_bin = false
`),
				ResourceName:    "synology_share.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

func TestShareCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-taken", "vol_path": "/volume1", "desc": "someone else's", "uuid": "u-theirs",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      shareConfig(f, `  name = "tfacc-taken"`),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+shared\s+folder.*import`),
		}},
	})

	if f.Calls("SYNO.Core.Share.create") != 0 || f.Calls("SYNO.Core.Share.set") != 0 {
		t.Fatal("a write was sent for an existing shared folder")
	}
}

func TestShareRenameAndMoveAreRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: shareConfig(f, `
  name                = "tfacc-before"
  deletion_protection = false
`)},
			{
				Config: shareConfig(f, `
  name                = "tfacc-after"
  deletion_protection = false
`),
				ExpectError: regexp.MustCompile(`Renaming a shared folder is not supported`),
			},
			{
				Config: acctest.FakeConfig(f, `
resource "synology_share" "test" {
  name                = "tfacc-before"
  volume              = "/volume2"
  deletion_protection = false
}
`),
				ExpectError: regexp.MustCompile(`Moving a shared folder is not supported`),
			},
		},
	})
}

func TestShareInvalidVolume(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PlanOnly: true,
			Config: acctest.FakeConfig(f, `
resource "synology_share" "test" {
  name   = "tfacc-vol"
  volume = "/volume1/"
}
`),
			ExpectError: regexp.MustCompile(`Invalid volume path`),
		}},
	})
}

func TestShareDeletionProtection(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-kept"),
		Steps: []resource.TestStep{
			{
				Config: shareConfig(f, `  name = "tfacc-kept"`),
				Check:  resource.TestCheckResourceAttr("synology_share.test", "deletion_protection", "true"),
			},
			{
				Config:      acctest.FakeConfig(f, ``),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				Config: shareConfig(f, `
  name                = "tfacc-kept"
  deletion_protection = false
`),
				Check: shareExists(f, "tfacc-kept"),
			},
		},
	})
}

// A protected shared folder that disappears stays in state, plans fail while
// the configuration keeps it protected, it is found again when it comes back,
// and deletion_protection = false replaces it with a new one.
func TestShareMissingWhileProtected(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	protected := shareConfig(f, `  name = "tfacc-gone"`)

	var removed map[string]any
	var firstUUID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-gone"),
		Steps: []resource.TestStep{
			{
				Config: protected,
				Check: func(s *terraform.State) error {
					firstUUID = s.RootModule().Resources["synology_share.test"].Primary.Attributes["uuid"]
					return nil
				},
			},
			{
				PreConfig:   func() { removed = f.RemoveShare("tfacc-gone") },
				Config:      protected,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Protected shared folder is missing on DSM`),
			},
			{
				// The volume came back: the next plan is empty again.
				PreConfig: func() { f.AddShare(removed) },
				Config:    protected,
				PlanOnly:  true,
			},
			{
				PreConfig: func() { f.RemoveShare("tfacc-gone") },
				Config: shareConfig(f, `
  name                = "tfacc-gone"
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					shareExists(f, "tfacc-gone"),
					func(s *terraform.State) error {
						if got := s.RootModule().Resources["synology_share.test"].Primary.Attributes["uuid"]; got == firstUUID {
							return fmt.Errorf("uuid %s did not change; the shared folder was not created again", got)
						}
						return nil
					},
				),
			},
		},
	})

	if n := f.Calls("SYNO.Core.Share.delete"); n != 1 {
		t.Fatalf("delete sent %d times, want 1 (the final destroy only)", n)
	}
}

// Removing a protected, missing shared folder from the configuration forgets
// it without a delete.
func TestShareMissingWhileProtectedCanBeForgotten(t *testing.T) {
	t.Parallel()

	for name, forget := range map[string]string{
		"resource removed": ``,
		"removed block": `
removed {
  from = synology_share.test

  lifecycle {
    destroy = false
  }
}
`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: shareConfig(f, `  name = "tfacc-forget"`)},
					{
						PreConfig: func() { f.RemoveShare("tfacc-forget") },
						Config:    acctest.FakeConfig(f, forget),
						Check: func(s *terraform.State) error {
							if _, ok := s.RootModule().Resources["synology_share.test"]; ok {
								return fmt.Errorf("the shared folder is still in state")
							}
							return nil
						},
					},
				},
			})

			if f.Calls("SYNO.Core.Share.delete") != 0 {
				t.Fatal("a delete was sent for a missing shared folder")
			}
		})
	}
}

// An unprotected shared folder that disappears is planned for creation again.
func TestShareMissingWhileUnprotectedIsRecreated(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := shareConfig(f, `
  name                = "tfacc-loose"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.RemoveShare("tfacc-loose") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestShareImportOfMissingNameFails(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
import {
  to = synology_share.test
  id = "tfacc-nothere"
}

resource "synology_share" "test" {
  name   = "tfacc-nothere"
  volume = "/volume1"
}
`),
			ExpectError: regexp.MustCompile(`(?i)cannot\s+import\s+non-existent`),
		}},
	})
}

func TestShareReplacedOutsideTerraformIsAnError(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := shareConfig(f, `
  name                = "tfacc-swapped"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.ReplaceShare("tfacc-swapped") },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Let the post-test destroy find the shared folder it recorded.
				PreConfig: func() { f.RemoveShare("tfacc-swapped") },
				Config:    config,
			},
		},
	})
}

// DSM answering "busy" without acting is waited out and sent again.
func TestShareBusyIsRetried(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-busy"),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailOnce("SYNO.Core.Share.create", dsmshare.CodeBusy) },
			Config: shareConfig(f, `
  name                = "tfacc-busy"
  deletion_protection = false
`),
			Check: shareExists(f, "tfacc-busy"),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.create"); n != 2 {
		t.Fatalf("create sent %d times, want 2", n)
	}
}

// "Busy" after the create took effect is never sent again, and the folder,
// whose owner is unknown, is not adopted.
func TestShareBusyAfterEffectIsNotResent(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.Share.create", dsmshare.CodeBusy) },
			Config: shareConfig(f, `
  name                = "tfacc-busy2"
  deletion_protection = false
`),
			ExpectError: regexp.MustCompile(`Creating DSM shared folder`),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// A create whose outcome is unknown is re-read, saved and reported, never sent
// again.
func TestShareCreateWithLostReplyIsNotResent(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.Share.create", 117) },
			Config: shareConfig(f, `
  name                = "tfacc-lost"
  deletion_protection = false
`),
			ExpectError: regexp.MustCompile(`DSM shared folder created, but the reply was lost`),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// A shared folder DSM lists without its uuid cannot be bound to state, so the
// provider refuses to manage it rather than track it by name alone.
func TestShareWithoutUUIDIsRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-nouuid", "vol_path": "/volume1", "desc": "",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
import {
  to = synology_share.test
  id = "tfacc-nouuid"
}

resource "synology_share" "test" {
  name                = "tfacc-nouuid"
  volume              = "/volume1"
  deletion_protection = false
}
`),
			ExpectError: regexp.MustCompile(`without\s+a\s+uuid`),
		}},
	})

	if f.Calls("SYNO.Core.Share.delete") != 0 || f.Share("tfacc-nouuid") == nil {
		t.Fatal("a shared folder without a uuid was deleted")
	}
}

func TestShareDescriptionLimit(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: shareConfig(f, `
  name        = "tfacc-long"
  description = "`+strings.Repeat("d", 65)+`"
`),
			ExpectError: regexp.MustCompile(`Description too long`),
		}},
	})

	if f.Calls("SYNO.Core.Share.create") != 0 {
		t.Fatal("a create was sent with a description DSM refuses")
	}
}

// A name taken between the existence check and the create (DSM code 3301)
// belongs to someone else: nothing enters state.
func TestShareCreateRaceIsNotAdopted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := shareConfig(f, `
  name                = "tfacc-race"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.Share.create", dsmshare.CodeExists) },
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)appeared\s+in\s+DSM\s+while`),
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPreRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("synology_share.test", plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

// A delete answered with "no such shared folder" (402) is done, not an error.
func TestShareDeleteOfVanishedFolder(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := shareConfig(f, `
  name                = "tfacc-vanish"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-vanish"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.Share.delete", dsmshare.CodeNotFound) },
				Config:    config,
				Destroy:   true,
			},
		},
	})
}

// The optional settings: set on create, changed in place, and imported without a
// diff.
func TestShareOptionalSettings(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	dsmHolds := func(want map[string]any) resource.TestCheckFunc {
		return func(*terraform.State) error {
			sh := f.Share("tfacc-opt")
			for k, v := range want {
				if fmt.Sprint(sh[k]) != fmt.Sprint(v) {
					return fmt.Errorf("DSM holds %s = %v, want %v", k, sh[k], v)
				}
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             shareGone(f, "tfacc-opt"),
		Steps: []resource.TestStep{
			{
				Config: shareConfig(f, `
  name                = "tfacc-opt"
  hide_unreadable     = true
  copy_on_write       = true
  quota_mb            = 1024
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "hide_unreadable", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "copy_on_write", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "compression", "false"),
					resource.TestCheckResourceAttr("synology_share.test", "quota_mb", "1024"),
					dsmHolds(map[string]any{"hide_unreadable": true, "enable_share_cow": true, "quota_value": 1024}),
				),
			},
			{
				// The compression change runs as a background task, which the
				// update waits out.
				PreConfig: func() { f.ShareApplying("tfacc-opt", 1) },
				Config: shareConfig(f, `
  name                = "tfacc-opt"
  hide_unreadable     = false
  compression         = true
  quota_mb            = 2048
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "compression", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "quota_mb", "2048"),
					resource.TestCheckResourceAttr("synology_share.test", "copy_on_write", "true"),
					dsmHolds(map[string]any{"hide_unreadable": false, "enable_share_compress": true, "quota_value": 2048}),
				),
			},
			{
				Config: shareConfig(f, `
  name                = "tfacc-opt"
  compression         = false
  quota_mb            = 0
  deletion_protection = false
`),
				Check: dsmHolds(map[string]any{"enable_share_compress": false, "quota_value": 0, "hide_unreadable": false}),
			},
			{
				// Copy-on-write changes as a background task too.
				PreConfig: func() { f.ShareApplying("tfacc-opt", 1) },
				Config: shareConfig(f, `
  name                = "tfacc-opt"
  copy_on_write       = false
  deletion_protection = false
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "copy_on_write", "false"),
					dsmHolds(map[string]any{"enable_share_cow": false, "enable_share_compress": false}),
				),
			},
			{
				ResourceName:            "synology_share.test",
				ImportState:             true,
				ImportStateId:           "tfacc-opt",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
		},
	})

	if n := f.Calls("SYNO.Core.Share.set"); n != 3 {
		t.Errorf("set sent %d times, want 3: settings DSM already shows are not sent", n)
	}
}

// Optional settings left out of the configuration show what DSM has, and a
// change made in DSM plans nothing.
func TestShareUnsetSettingsAreNotManaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := shareConfig(f, `
  name                = "tfacc-unset"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "copy_on_write", "true"),
					resource.TestCheckResourceAttr("synology_share.test", "compression", "false"),
					resource.TestCheckResourceAttr("synology_share.test", "hide_unreadable", "false"),
					resource.TestCheckResourceAttr("synology_share.test", "quota_mb", "0"),
				),
			},
			{
				PreConfig: func() {
					f.SetShareField("tfacc-unset", "quota_value", int64(500))
					f.SetShareField("tfacc-unset", "hide_unreadable", true)
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_share.test", "quota_mb", "500"),
					resource.TestCheckResourceAttr("synology_share.test", "hide_unreadable", "true"),
				),
			},
		},
	})

	if n := f.Calls("SYNO.Core.Share.set"); n != 0 {
		t.Errorf("set sent %d times; settings left out are never written", n)
	}
}

// The volume is checked at plan time: a missing, read-only or non-btrfs
// volume, and a quota the volume cannot take, fail before anything is sent. One
// run for each kind of check; TestCheckSettingsFit and TestUnwritable cover the
// rest.
func TestShareVolumeChecks(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		volume map[string]any
		path   string
		body   string
		want   string
	}{
		"missing":   {path: "/volume9", want: `Volume not found`},
		"read-only": {volume: map[string]any{"readonly": true}, path: "/volume2", want: `is read-only`},
		"ext4 compression": {volume: map[string]any{"fs_type": "ext4"}, path: "/volume2", body: `  compression = true`,
			want: `(?s)Setting needs a btrfs.*compression`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			if c.volume != nil {
				v := map[string]any{
					"volume_path": c.path, "fs_type": "btrfs", "volume_attribute": "generic", "volume_quota_status": "v2",
					"status": "normal", "readonly": false, "crashed": false, "size_total_byte": "1073741824",
				}
				for k, x := range c.volume {
					v[k] = x
				}

				f.SetVolume(v)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_share" "test" {
  name   = "tfacc-vol"
  volume = %q
%s
}
`, c.path, c.body)),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if f.Calls("SYNO.Core.Share.create") != 0 {
				t.Fatal("a create was sent for a volume that cannot take it")
			}
		})
	}
}

// On another file system a btrfs-only setting still unknown at plan time is
// checked once it is known: null passes, a value is refused before any write.
func TestShareVolumeChecksWaitForUnknownValues(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		input bool
		want  string
	}{
		"resolves to null":    {input: false},
		"resolves to a value": {input: true, want: `(?s)Setting needs a btrfs.*compression`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.SetVolume(map[string]any{
				"volume_path": "/volume2", "fs_type": "ext4", "volume_attribute": "generic", "volume_quota_status": "v2",
				"status": "normal", "readonly": false, "crashed": false, "size_total_byte": "1073741824",
			})

			step := resource.TestStep{
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "x" {
  input = %t
}

resource "synology_share" "test" {
  name                = "tfacc-vol"
  volume              = "/volume2"
  compression         = terraform_data.x.output ? true : null
  deletion_protection = false
}
`, c.input)),
			}
			if c.want != "" {
				step.ExpectError = regexp.MustCompile(c.want)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step},
			})

			want := 1
			if c.want != "" {
				want = 0
			}

			if created := f.Calls("SYNO.Core.Share.create"); created != want {
				t.Errorf("%d creates were sent, want %d", created, want)
			}
		})
	}
}

// Compression needs copy-on-write: the configuration is refused before DSM
// refuses it.
func TestShareCompressionNeedsCopyOnWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: shareConfig(f, `
  name          = "tfacc-cmp"
  copy_on_write = false
  compression   = true
`),
				ExpectError: regexp.MustCompile(`Compression needs copy-on-write`),
			},
			{
				Config: shareConfig(f, `
  name     = "tfacc-cmp"
  quota_mb = -1
`),
				ExpectError: regexp.MustCompile(`Invalid quota`),
			},
		},
	})
}

// A background task DSM never finishes within the timeout is reported, and
// state keeps what DSM shows.
func TestShareCompressionTaskTimesOut(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: shareConfig(f, `
  name                = "tfacc-slow"
  deletion_protection = false
`)},
			{
				PreConfig: func() { f.ShareApplying("tfacc-slow", 1000) },
				Config: shareConfig(f, `
  name                = "tfacc-slow"
  compression         = true
  deletion_protection = false
`),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				PreConfig: func() { f.ShareApplying("tfacc-slow", 0); f.SetShareField("tfacc-slow", "is_applying_settings", false) },
				Config: shareConfig(f, `
  name                = "tfacc-slow"
  compression         = true
  deletion_protection = false
`),
				Check: resource.TestCheckResourceAttr("synology_share.test", "compression", "true"),
			},
		},
	})
}

// A set carrying the optional settings whose reply is lost but that took
// effect warns; one DSM acknowledges but never applies fails; neither is
// sent again.
func TestShareOptionalSettingsUncertainWrites(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		inject func(*dsmfake.Fake)
		want   string
	}{
		"lost reply": {func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.Share.set", 117) }, ``},
		"ignored":    {func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.Share.set") }, `DSM accepted the change, but did not show it`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			step := resource.TestStep{
				PreConfig: func() { c.inject(f) },
				Config: shareConfig(f, `
  name                = "tfacc-unsure"
  compression         = true
  quota_mb            = 100
  deletion_protection = false
`),
			}

			if c.want != "" {
				step.ExpectError = regexp.MustCompile(c.want)
			} else {
				// The lost reply is a warning: DSM shows the change.
				step.Check = resource.TestCheckResourceAttr("synology_share.test", "quota_mb", "100")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: shareConfig(f, `
  name                = "tfacc-unsure"
  deletion_protection = false
`)},
					step,
				},
			})

			if n := f.Calls("SYNO.Core.Share.set"); n != 1 {
				t.Errorf("set sent %d times; a write is never sent again", n)
			}
		})
	}
}

// Compression and copy-on-write are sent at create when configured.
func TestShareCreateWithCompressionOrWithoutCopyOnWrite(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		body string
		want map[string]any
	}{
		"compression":           {"  compression = true", map[string]any{"enable_share_cow": true, "enable_share_compress": true}},
		"without copy-on-write": {"  copy_on_write = false", map[string]any{"enable_share_cow": false, "enable_share_compress": false}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: shareConfig(f, "  name                = \"tfacc-new\"\n  deletion_protection = false\n"+c.body),
					Check: func(*terraform.State) error {
						sh := f.Share("tfacc-new")
						for k, v := range c.want {
							if sh[k] != v {
								return fmt.Errorf("DSM holds %s = %v, want %v", k, sh[k], v)
							}
						}
						return nil
					},
				}},
			})

			if n := f.Calls("SYNO.Core.Share.set"); n != 0 {
				t.Errorf("set sent %d times; the create carries the settings", n)
			}
		})
	}
}

// Compression on a shared folder whose copy-on-write is off is refused at plan
// time, also when the configuration leaves copy_on_write out and state knows
// it is off. DSM refuses it with a generic 3300.
func TestShareCompressionOnShareWithoutCopyOnWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: shareConfig(f, `
  name                = "tfacc-nocow"
  copy_on_write       = false
  deletion_protection = false
`)},
			{
				Config: shareConfig(f, `
  name                = "tfacc-nocow"
  compression         = true
  deletion_protection = false
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)Compression needs copy-on-write.*copy_on_write\s+=\s+false`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.Share.set"); n != 0 {
		t.Errorf("set sent %d times", n)
	}
}

// A setting the configuration leaves out is not managed: an update of another
// attribute never writes it, even when DSM changed it after state was last
// read (a saved plan applied later, or a plan made with -refresh=false).
func TestShareUnmanagedSettingKeptByUpdate(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		key   string
		value any
	}{
		{"hide_unreadable", true},
		{"enable_share_compress", true},
		{"quota_value", int64(500)},
	} {
		t.Run(c.key, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: shareConfig(f, `
  name                = "tfacc-unmanaged"
  deletion_protection = false
`)},
					{
						// Changed in DSM after state was last read.
						PreConfig: func() { f.SetShareField("tfacc-unmanaged", c.key, c.value) },
						Config: shareConfig(f, `
  name                = "tfacc-unmanaged"
  description         = "changed"
  deletion_protection = false
`),
						Check: func(*terraform.State) error {
							sh := f.Share("tfacc-unmanaged")
							if got := sh[c.key]; got != c.value {
								return fmt.Errorf("DSM's %s is %v after the update; a setting the configuration leaves out was written", c.key, got)
							}

							if sh["desc"] != "changed" {
								return fmt.Errorf("DSM's description is %v, want changed", sh["desc"])
							}

							return nil
						},
					},
				},
			})
		})
	}
}

// Only deletion_protection changes, and DSM changed a setting the
// configuration leaves out after state was last read: nothing is written, and
// state keeps the planned value until the next refresh.
func TestShareUnmanagedSettingKeptWhenNothingToWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: shareConfig(f, `
  name                = "tfacc-unmanaged"
  deletion_protection = true
`)},
			{
				// Changed in DSM after state was last read.
				PreConfig: func() { f.SetShareField("tfacc-unmanaged", "hide_unreadable", true) },
				Config: shareConfig(f, `
  name                = "tfacc-unmanaged"
  deletion_protection = false
`),
				Check: func(*terraform.State) error {
					if got := f.Share("tfacc-unmanaged")["hide_unreadable"]; got != true {
						return fmt.Errorf("DSM's hide_unreadable is %v after the update", got)
					}

					if n := f.Calls("SYNO.Core.Share.set"); n != 0 {
						return fmt.Errorf("set sent %d times; only deletion_protection changed", n)
					}

					return nil
				},
			},
		},
	})
}

// DSM changing between the plan and the apply stops an update or a delete before
// it writes: the shared folder is another one of the same name, or gone.
func TestShareChangedAfterThePlan(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		change  func(*dsmfake.Fake)
		destroy bool
		want    string
	}{
		"update of a replaced folder": {
			change: func(f *dsmfake.Fake) { f.ReplaceShare("tfacc-moved") },
			want:   `Shared folder was replaced outside Terraform`,
		},
		"update of a missing folder": {
			change: func(f *dsmfake.Fake) { f.RemoveShare("tfacc-moved") },
			want:   `Shared folder is missing on DSM`,
		},
		"delete of a replaced folder": {
			change:  func(f *dsmfake.Fake) { f.ReplaceShare("tfacc-moved") },
			destroy: true,
			want:    `Shared folder was replaced outside Terraform`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			config := func(description string) string {
				return shareConfig(f, fmt.Sprintf(`
  name                = "tfacc-moved"
  description         = %q
  deletion_protection = false
`, description))
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config("before")},
					{
						Config:  config("after"),
						Destroy: c.destroy,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { c.change(f) })},
						},
						ExpectError: regexp.MustCompile(c.want),
					},
					{
						// Nothing left for the final destroy to refuse.
						PreConfig: func() { f.RemoveShare("tfacc-moved") },
						Config:    config("after"),
						Destroy:   true,
					},
				},
			})

			if n := f.Calls("SYNO.Core.Share.set") + f.Calls("SYNO.Core.Share.delete"); n != 0 {
				t.Errorf("%d writes were sent to a shared folder that is not the one in state", n)
			}
		})
	}
}

// A protected shared folder that is missing when its removal is planned, and
// back when it is applied, is not deleted.
func TestShareProtectedBackBeforeDelete(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	var removed map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: shareConfig(f, `  name = "tfacc-back"`)},
			{
				PreConfig: func() { removed = f.RemoveShare("tfacc-back") },
				Config:    acctest.FakeConfig(f, ``),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.AddShare(removed) })},
				},
				ExpectError: regexp.MustCompile(`Protected shared folder is back on DSM`),
			},
			{
				Config: shareConfig(f, `
  name                = "tfacc-back"
  deletion_protection = false
`),
				Check: func(*terraform.State) error {
					if n := f.Calls("SYNO.Core.Share.delete"); n != 0 {
						return fmt.Errorf("delete sent %d times for a protected shared folder", n)
					}

					return nil
				},
			},
		},
	})
}

// A create DSM acknowledges without a shared folder appearing leaves nothing in
// state.
func TestShareCreateDidNotAppear(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.IgnoreOnce("SYNO.Core.Share.create") },
			Config:      shareConfig(f, `  name = "tfacc-absent"`),
			ExpectError: regexp.MustCompile(`DSM accepted the create, but the shared folder did not appear`),
		}},
	})
}
