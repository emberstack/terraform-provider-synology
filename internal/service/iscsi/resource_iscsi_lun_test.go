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

// unprotected lets a test's destroy delete the LUN.
const unprotected = "deletion_protection = false"

// lunBody is the body of a LUN named name, with extra lines.
func lunBody(name string, size int64, extra ...string) string {
	lines := append([]string{fmt.Sprintf("name = %q", name), fmt.Sprintf("size_bytes = %d", size)}, extra...)
	return "  " + strings.Join(lines, "\n  ")
}

// changedAfterPlan are the plan checks of a step whose plan DSM moves on from.
func changedAfterPlan(change func()) resource.ConfigPlanChecks {
	return resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(change)}}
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
				Config: lunConfig(f, lunBody("tfacc-l", gib, `description = "first"`, unprotected)),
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
				Config: lunConfig(f, lunBody("tfacc-l", 2*gib, unprotected)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lunRes, "size_bytes", fmt.Sprint(2*gib)),
					resource.TestCheckResourceAttr(lunRes, "description", ""),
					lunHas(f, "tfacc-l", "", 2*gib),
				),
			},
			{
				// Only deletion_protection changes: nothing is written.
				PreConfig: func() { f.FailOnce("SYNO.Core.ISCSI.LUN.set", 117) },
				Config:    lunConfig(f, lunBody("tfacc-l", 2*gib)),
				Check:     resource.TestCheckResourceAttr(lunRes, "deletion_protection", "true"),
			},
			{
				ResourceName:            lunRes,
				ImportState:             true,
				ImportStateId:           "tfacc-l",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"deletion_protection"},
			},
			{
				Config:          lunConfig(f, lunBody("tfacc-l", 2*gib)),
				ResourceName:    lunRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: lunConfig(f, lunBody("tfacc-l", 2*gib, unprotected)),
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
			{Config: lunConfig(f, lunBody("tfacc-r", 2*gib, unprotected))},
			{
				Config:      lunConfig(f, lunBody("tfacc-r2", 2*gib, unprotected)),
				ExpectError: regexp.MustCompile(`Renaming an iSCSI LUN is not supported`),
			},
			{
				Config:      lunConfig(f, lunBody("tfacc-r", gib, unprotected)),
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
		"size too low":  {"  name = \"tfacc-v\"\n  size_bytes = 0\n", `Invalid LUN size`},
		"long text":     {fmt.Sprintf("  name = \"tfacc-v\"\n  size_bytes = %d\n  description = %q\n", gib, strings.Repeat("x", 128)), `Description too long`},
		"empty name":    {lunBody(" ", gib), `Empty LUN name`},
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

// DSM keeps a size that is not a whole number of GiB, on a create and when a
// LUN grows.
func TestISCSILUNSizeNotWholeGiB(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	created, grown := gib+1, gib+gib/2+1

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             lunGone(f, "tfacc-odd"),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, lunBody("tfacc-odd", created, unprotected)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lunRes, "size_bytes", fmt.Sprint(created)),
					lunHas(f, "tfacc-odd", "", created),
				),
			},
			{
				Config: lunConfig(f, lunBody("tfacc-odd", grown, unprotected)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(lunRes, "size_bytes", fmt.Sprint(grown)),
					lunHas(f, "tfacc-odd", "", grown),
				),
			},
		},
	})
}

func TestISCSILUNCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSILUN("tfacc-taken", "/volume1", "BLUN", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      lunConfig(f, lunBody("tfacc-taken", gib)),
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

	for name, location := range map[string]string{"an ext4 volume": "/volume2", "no volume": "/volume9"} {
		t.Run(name, func(t *testing.T) {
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
				Config:      lunConfig(f, lunBody("tfacc-lost", gib, unprotected)),
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				// Saved as tainted: the next plan replaces it.
				Config: lunConfig(f, lunBody("tfacc-lost", gib, unprotected)),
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

	for name, tc := range map[string]struct {
		code int
		want string
	}{
		"the name was taken meanwhile": {18990538, `(?s)appeared\s+in\s+DSM\s+while`},
		"the volume is full":           {18990002, `(?s)Creating DSM iSCSI LUN.*no\s+room`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.FailOnce("SYNO.Core.ISCSI.LUN.create", tc.code)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      lunConfig(f, lunBody("tfacc-refused", gib)),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// A create DSM acknowledged is saved only when DSM then lists the very LUN it
// made. When it does not, the next plan creates the LUN.
func TestISCSILUNCreatedButNotListed(t *testing.T) {
	t.Parallel()

	const name = "tfacc-race"

	for what, tc := range map[string]struct {
		during func(*dsmfake.Fake)
		want   string
	}{
		"deleted at once": {
			func(f *dsmfake.Fake) {
				f.AfterISCSI("SYNO.Core.ISCSI.LUN.create", func() { f.RemoveISCSILUN(name) })
			},
			`the iSCSI LUN did not appear`,
		},
		"replaced at once": {
			func(f *dsmfake.Fake) {
				f.AfterISCSI("SYNO.Core.ISCSI.LUN.create", func() { f.ReplaceISCSILUN(name) })
			},
			`DSM lists another iSCSI LUN under the name`,
		},
		"reply lost, being deleted": {
			func(f *dsmfake.Fake) {
				f.FailAfterOnce("SYNO.Core.ISCSI.LUN.create", 117)
				f.AfterISCSI("SYNO.Core.ISCSI.LUN.create", func() { f.StartDeletingISCSILUN(name) })
			},
			`Creating DSM iSCSI LUN`,
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			tc.during(f)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             lunGone(f, name),
				Steps: []resource.TestStep{
					{Config: lunConfig(f, lunBody(name, gib, unprotected)), ExpectError: regexp.MustCompile(tc.want)},
					{
						PreConfig: func() { f.RemoveISCSILUN(name) },
						Config:    lunConfig(f, lunBody(name, gib, unprotected)),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(lunRes, plancheck.ResourceActionCreate)},
						},
					},
				},
			})
		})
	}
}

// A LUN DSM is deleting is gone for Terraform, but its name is taken until DSM
// has finished.
func TestISCSILUNCreateWhileDeleting(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := lunConfig(f, lunBody("tfacc-busy", gib, unprotected))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-busy"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.StartDeletingISCSILUN("tfacc-busy") },
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)still\s+deleting\s+an\s+iSCSI\s+LUN`),
			},
			{PreConfig: func() { f.RemoveISCSILUN("tfacc-busy") }, Config: config},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.LUN.create"); n != 2 {
		t.Errorf("%d creates, want 2: none while DSM deletes the LUN", n)
	}
}

func TestISCSILUNDeletionProtection(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             lunGone(f, "tfacc-kept"),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, lunBody("tfacc-kept", gib)),
				Check:  resource.TestCheckResourceAttr(lunRes, "deletion_protection", "true"),
			},
			{
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{Config: lunConfig(f, lunBody("tfacc-kept", gib, unprotected))},
		},
	})
}

// A replacement is no destroy plan, so the plan does not refuse it: the delete
// does.
func TestISCSILUNReplaceKeepsProtected(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := lunConfig(f, lunBody("tfacc-kept", gib))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				Taint:       []string{lunRes},
				Config:      config,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				// Gone in DSM, so that the test has nothing to destroy.
				PreConfig: func() {
					if _, found := f.FindISCSILUN("tfacc-kept"); !found {
						t.Error("the protected LUN was deleted")
					}

					f.RemoveISCSILUN("tfacc-kept")
				},
				Config: acctest.FakeConfig(f, ""),
			},
		},
	})
}

// With deletion protection off, a LUN is deleted although a target presents it.
func TestISCSILUNMappedIsDeleted(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSITarget("tfacc-t", "iqn.2000-01.com.example:tfacc-t")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: lunConfig(f, lunBody("tfacc-m", gib, unprotected)),
				Check: func(*terraform.State) error {
					l, _ := f.FindISCSILUN("tfacc-m")
					f.MapISCSILUN("tfacc-t", l.UUID)

					return nil
				},
			},
			{Config: acctest.FakeConfig(f, ""), Check: lunGone(f, "tfacc-m")},
		},
	})

	if tg, found := f.FindISCSITarget("tfacc-t"); !found || len(tg.LUNs) != 0 {
		t.Errorf("the target = %+v (found %v); want it kept, without the LUN", tg, found)
	}
}

// What DSM holds may change between the plan and the apply: the apply then
// reads it again and writes nothing to a LUN it does not manage.
func TestISCSILUNChangedAfterPlan(t *testing.T) {
	t.Parallel()

	const name, list = "tfacc-moved", "SYNO.Core.ISCSI.LUN.list"

	described := lunBody(name, gib, `description = "x"`, unprotected)

	for what, tc := range map[string]struct {
		// body is the configuration of the changed plan; empty destroys.
		body   string
		change func(*dsmfake.Fake)
		want   string
	}{
		"update of a replaced LUN": {described, func(f *dsmfake.Fake) { f.ReplaceISCSILUN(name) }, `iSCSI LUN was replaced outside Terraform`},
		"update of a missing LUN":  {described, func(f *dsmfake.Fake) { f.RemoveISCSILUN(name) }, `iSCSI LUN is missing on DSM`},
		"update of a deleting LUN": {described, func(f *dsmfake.Fake) { f.StartDeletingISCSILUN(name) }, `iSCSI LUN is missing on DSM`},
		"delete of a replaced LUN": {"", func(f *dsmfake.Fake) { f.ReplaceISCSILUN(name) }, `iSCSI LUN was replaced outside Terraform`},
		"delete of a deleting LUN": {
			"", func(f *dsmfake.Fake) { f.StartDeletingISCSILUN(name) },
			`(?s)Waiting for DSM to delete the iSCSI LUN.*still\s+lists\s+it`,
		},
		// The reason DSM cannot be read is reported, not that it still lists
		// the LUN.
		"delete of a deleting LUN, then DSM fails": {
			"", func(f *dsmfake.Fake) {
				f.StartDeletingISCSILUN(name)
				f.AfterISCSI(list, func() { f.FailOnce(list, 101) })
			},
			`(?s)Waiting for DSM to delete the iSCSI LUN.*DSM\s+error\s+101`,
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			config := acctest.FakeConfig(f, "")
			if tc.body != "" {
				config = lunConfig(f, tc.body)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: lunConfig(f, lunBody(name, gib, unprotected))},
					{
						Config:           config,
						ConfigPlanChecks: changedAfterPlan(func() { tc.change(f) }),
						ExpectError:      regexp.MustCompile(tc.want),
					},
					{PreConfig: func() { f.RemoveISCSILUN(name) }, Config: acctest.FakeConfig(f, "")},
				},
			})

			if n := f.Calls("SYNO.Core.ISCSI.LUN.set") + f.Calls("SYNO.Core.ISCSI.LUN.delete"); n != 0 {
				t.Errorf("%d writes; the apply must write nothing", n)
			}
		})
	}
}

// A destroy that finds DSM deleting the LUN already waits for it.
func TestISCSILUNDeleteWaitsForDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: lunConfig(f, lunBody("tfacc-going", gib, unprotected))},
			{
				Config: acctest.FakeConfig(f, ""),
				ConfigPlanChecks: changedAfterPlan(func() {
					f.StartDeletingISCSILUN("tfacc-going")
					f.AfterISCSI("SYNO.Core.ISCSI.LUN.list", func() { f.RemoveISCSILUN("tfacc-going") })
				}),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.LUN.delete"); n != 0 {
		t.Errorf("%d deletes of a LUN DSM was deleting", n)
	}
}

func TestISCSILUNReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	body := lunBody("tfacc-rep", gib, unprotected)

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
	body := lunBody("tfacc-del", gib, unprotected)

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
			{Config: lunConfig(f, lunBody("tfacc-ig", gib, unprotected))},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Core.ISCSI.LUN.set") },
				Config:      lunConfig(f, lunBody("tfacc-ig", gib, `description = "x"`, unprotected)),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{Config: lunConfig(f, lunBody("tfacc-ig", gib, `description = "x"`, unprotected))},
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
			{Config: lunConfig(f, lunBody("tfacc-forget", gib))},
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
