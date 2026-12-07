package iscsi_test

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

const (
	gib    = int64(1) << 30
	lunRes = "synology_iscsi_lun.test"
)

func lunConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_iscsi_lun\" \"test\" {\n  location = \"/volume1\"\n"+body+"\n}\n")
}

func lunGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, found := f.FindISCSILUN(name); found {
			return fmt.Errorf("LUN %s still exists", name)
		}

		return nil
	}
}

func lunHas(f *dsmfake.Fake, name, description string, size int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		l, found := f.FindISCSILUN(name)
		if !found || l.Description != description || l.Size != size || l.Type != "BLUN" {
			return fmt.Errorf("DSM holds %+v (found %v)", l, found)
		}

		return nil
	}
}

func TestISCSILUNLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             lunGone(f, "tfacc-l"),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, fmt.Sprintf(`
  name                = "tfacc-l"
  size_bytes          = %d
  description         = "first"
  deletion_protection = false
`, gib)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lunRes, "id", "tfacc-l"),
					resource.TestCheckResourceAttr(lunRes, "location", "/volume1"),
					resource.TestCheckResourceAttr(lunRes, "size_bytes", fmt.Sprint(gib)),
					resource.TestCheckResourceAttr(lunRes, "description", "first"),
					resource.TestCheckResourceAttr(lunRes, "type", "BLUN"),
					resource.TestCheckResourceAttrSet(lunRes, "uuid"),
					lunHas(f, "tfacc-l", "first", gib),
				),
			},
			{
				// Grow, and clear the description.
				Config: lunConfig(f, fmt.Sprintf(`
  name                = "tfacc-l"
  size_bytes          = %d
  deletion_protection = false
`, 2*gib)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lunRes, "size_bytes", fmt.Sprint(2*gib)),
					resource.TestCheckResourceAttr(lunRes, "description", ""),
					lunHas(f, "tfacc-l", "", 2*gib),
				),
			},
			{
				// Only deletion_protection changes: nothing is written.
				PreConfig: func() { f.FailOnce("SYNO.Core.ISCSI.LUN.set", 117) },
				Config: lunConfig(f, fmt.Sprintf(`
  name       = "tfacc-l"
  size_bytes = %d
`, 2*gib)),
				Check: resource.TestCheckResourceAttr(lunRes, "deletion_protection", "true"),
			},
			{
				ResourceName:            lunRes,
				ImportState:             true,
				ImportStateId:           "tfacc-l",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				Config: lunConfig(f, fmt.Sprintf(`
  name       = "tfacc-l"
  size_bytes = %d
`, 2*gib)),
				ResourceName:    lunRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: lunConfig(f, fmt.Sprintf(`
  name                = "tfacc-l"
  size_bytes          = %d
  deletion_protection = false
`, 2*gib)),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.LUN.set"); n != 1 {
		t.Errorf("%d set calls; want the grow only", n)
	}
}

func TestISCSILUNRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-r"),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-r\"\n  size_bytes = %d\n  deletion_protection = false\n", 2*gib))},
			{
				Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-r2\"\n  size_bytes = %d\n  deletion_protection = false\n", 2*gib)),
				ExpectError: regexp.MustCompile(`Renaming an iSCSI LUN is not supported`),
			},
			{
				Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-r\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)),
				ExpectError: regexp.MustCompile(`Shrinking an iSCSI LUN is not supported`),
			},
			{
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_lun" "test" {
  name                = "tfacc-r"
  location            = "/volume2"
  size_bytes          = %d
  deletion_protection = false
}
`, 2*gib)),
				ExpectError: regexp.MustCompile(`Moving an iSCSI LUN is not supported`),
			},
		},
	})
}

func TestISCSILUNInvalidConfig(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for name, tc := range map[string]struct{ body, want string }{
		"size not GiB":  {fmt.Sprintf("  name = \"tfacc-v\"\n  size_bytes = %d\n", gib+1), `Invalid LUN size`},
		"size too low":  {"  name = \"tfacc-v\"\n  size_bytes = 0\n", `Invalid LUN size`},
		"long text":     {fmt.Sprintf("  name = \"tfacc-v\"\n  size_bytes = %d\n  description = %q\n", gib, strings.Repeat("x", 129)), `Description too long`},
		"empty name":    {fmt.Sprintf("  name = \" \"\n  size_bytes = %d\n", gib), `Empty LUN name`},
		"relative path": {fmt.Sprintf("  name = \"tfacc-v\"\n  size_bytes = %d\n  location = \"volume1\"\n", gib), `Invalid volume path`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			config := lunConfig(f, tc.body)
			if name == "relative path" {
				config = acctest.FakeConfig(f, "resource \"synology_iscsi_lun\" \"test\" {\n"+tc.body+"}\n")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{PlanOnly: true, Config: config, ExpectError: regexp.MustCompile(tc.want)}},
			})
		})
	}
}

func TestISCSILUNCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSILUN("tfacc-taken", "/volume1", "BLUN", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-taken\"\n  size_bytes = %d\n", gib)),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+an\s+iSCSI\s+LUN.*import`),
		}},
	})

	if f.Calls("SYNO.Core.ISCSI.LUN.create") != 0 {
		t.Fatal("a create was sent for an existing LUN")
	}
}

func TestISCSILUNNeedsBtrfs(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddVolume("/volume2", "ext4", "/dev/md3")

	for _, location := range []string{"/volume2", "/volume9"} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps: []resource.TestStep{{
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_lun" "test" {
  name       = "tfacc-fs"
  location   = %q
  size_bytes = %d
}
`, location, gib)),
				ExpectError: regexp.MustCompile(`Not a Btrfs volume`),
			}},
		})
	}

	if f.Calls("SYNO.Core.ISCSI.LUN.create") != 0 {
		t.Fatal("a create was sent for a volume that is not Btrfs")
	}
}

func TestISCSILUNCreateReplyLost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce("SYNO.Core.ISCSI.LUN.create", 117)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-lost\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)),
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				// Saved as tainted: the next plan replaces it.
				Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-lost\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(lunRes, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.LUN.create"); n != 2 {
		t.Errorf("%d creates; the lost one must not be sent again within its apply", n)
	}
}

func TestISCSILUNCreateRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce("SYNO.Core.ISCSI.LUN.create", 18990538)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-race\"\n  size_bytes = %d\n", gib)),
			ExpectError: regexp.MustCompile(`(?s)appeared\s+in\s+DSM\s+while`),
		}},
	})

	f2 := dsmfake.New(t)
	f2.FailOnce("SYNO.Core.ISCSI.LUN.create", 18990002)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f2),
		Steps: []resource.TestStep{{
			Config:      lunConfig(f2, fmt.Sprintf("  name = \"tfacc-full\"\n  size_bytes = %d\n", gib)),
			ExpectError: regexp.MustCompile(`(?s)Creating DSM iSCSI LUN.*no\s+room`),
		}},
	})
}

func TestISCSILUNDeletionProtection(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-kept"),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-kept\"\n  size_bytes = %d\n", gib)),
				Check:  resource.TestCheckResourceAttr(lunRes, "deletion_protection", "true"),
			},
			{
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-kept\"\n  size_bytes = %d\n  deletion_protection = false\n", gib))},
		},
	})
}

func TestISCSILUNMappedIsNotDeleted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSITarget("tfacc-t", "iqn.2000-01.com.example:tfacc-t")

	body := fmt.Sprintf("  name = \"tfacc-m\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-m"),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, body),
				Check: func(*terraform.State) error {
					l, _ := f.FindISCSILUN("tfacc-m")
					f.MapISCSILUN("tfacc-t", l.UUID)

					return nil
				},
			},
			{
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`still presented by a target`),
			},
			{
				PreConfig: func() { f.RemoveISCSITarget("tfacc-t") },
				Config:    lunConfig(f, body),
			},
		},
	})
}

func TestISCSILUNReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	body := fmt.Sprintf("  name = \"tfacc-rep\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, body)},
			{
				PreConfig:   func() { f.ReplaceISCSILUN("tfacc-rep") },
				Config:      lunConfig(f, body),
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Forget it, so the test's destroy leaves DSM's LUN alone.
				Config: acctest.FakeConfig(f, "removed {\n  from = synology_iscsi_lun.test\n  lifecycle {\n    destroy = false\n  }\n}\n"),
			},
		},
	})

	if _, found := f.FindISCSILUN("tfacc-rep"); !found {
		t.Fatal("the replacement LUN was deleted")
	}
}

func TestISCSILUNDeletedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	body := fmt.Sprintf("  name = \"tfacc-del\"\n  size_bytes = %d\n  deletion_protection = false\n", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-del"),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, body)},
			{
				// Gone in DSM: the next apply creates it again.
				PreConfig: func() { f.RemoveISCSILUN("tfacc-del") },
				Config:    lunConfig(f, body),
				Check:     lunHas(f, "tfacc-del", "", gib),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.LUN.create"); n != 2 {
		t.Errorf("%d creates, want 2", n)
	}
}

func TestISCSILUNUpdateIgnored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-ig\"\n  size_bytes = %d\n  deletion_protection = false\n", gib))},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.ISCSI.LUN.set") },
				Config:      lunConfig(f, fmt.Sprintf("  name = \"tfacc-ig\"\n  size_bytes = %d\n  description = \"x\"\n  deletion_protection = false\n", gib)),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-ig\"\n  size_bytes = %d\n  description = \"x\"\n  deletion_protection = false\n", gib))},
		},
	})
}

// The protection error tells users to
// forget a protected LUN with a removed block (lifecycle { destroy = false }).
// That must plan and apply without the protection error, and keep the LUN.
func TestISCSILUNRemovedBlockForgets(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, fmt.Sprintf("  name = \"tfacc-forget\"\n  size_bytes = %d\n", gib))},
			{
				Config: acctest.FakeConfig(f, "\nremoved {\n  from = synology_iscsi_lun.test\n  lifecycle {\n    destroy = false\n  }\n}\n"),
				Check: func(*terraform.State) error {
					if _, found := f.FindISCSILUN("tfacc-forget"); !found {
						return fmt.Errorf("the LUN was deleted")
					}

					return nil
				},
			},
		},
	})
}
