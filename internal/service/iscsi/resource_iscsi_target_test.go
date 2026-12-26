package iscsi_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	targetRes = "synology_iscsi_target.test"
	iqn       = "iqn.2000-01.com.example:tfacc-t"
	pass1     = "Tfacc-secret1" //nolint:gosec // A test CHAP secret for the fake and the test DSM.
	pass2     = "Tfacc-secret2" //nolint:gosec // As pass1.
	mutual1   = "Tfacc-mutual1"
)

// targetConfig is a LUN and a target with body.
func targetConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_lun" "data" {
  name                = "tfacc-data"
  location            = "/volume1"
  size_bytes          = %d
  deletion_protection = false
}

resource "synology_iscsi_target" "test" {
  name = "tfacc-t"
%s
}
`, gib, body))
}

// bareTargetConfig is a target with the IQN q and extra lines, without a LUN.
func bareTargetConfig(f *dsmfake.Fake, q string, extra ...string) string {
	lines := append([]string{`name = "tfacc-t"`, fmt.Sprintf("iqn = %q", q)}, extra...)

	return acctest.FakeConfig(f, "\nresource \"synology_iscsi_target\" \"test\" {\n  "+strings.Join(lines, "\n  ")+"\n}\n")
}

func targetHas(f *dsmfake.Fake, check func(dsmfake.ISCSITarget) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		t, found := f.FindISCSITarget("tfacc-t")
		if !found {
			return fmt.Errorf("target tfacc-t is missing")
		}

		return check(t)
	}
}

func password(f *dsmfake.Fake, want string, mutual bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !f.ISCSITargetPassword("tfacc-t", want, mutual) {
			return fmt.Errorf("DSM does not hold the expected password (mutual %v)", mutual)
		}

		return nil
	}
}

func targetGone(f *dsmfake.Fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, found := f.FindISCSITarget("tfacc-t"); found {
			return fmt.Errorf("target tfacc-t still exists")
		}

		return nil
	}
}

// guarded are provider factories with the write guard on, as in acceptance
// tests: every LUN and target write must name objects the provider read.
func guarded(f *dsmfake.Fake) map[string]func() (tfprotov6.ProviderServer, error) {
	return acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, acctest.Prefix))
}

func TestISCSITargetLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(targetGone(f), lunGone(f, "tfacc-data")),
		Steps: []resource.TestStep{
			{
				Config: targetConfig(f, fmt.Sprintf(`
  iqn                      = %q
  chap_user                = "tfaccuser"
  chap_password_wo         = %q
  chap_password_wo_version = 1
  lun_uuids                = [synology_iscsi_lun.data.uuid]
`, iqn, pass1)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(targetRes, "id", "tfacc-t"),
					resource.TestCheckResourceAttr(targetRes, "iqn", iqn),
					resource.TestCheckResourceAttr(targetRes, "chap_user", "tfaccuser"),
					resource.TestCheckNoResourceAttr(targetRes, "chap_password_wo"),
					resource.TestCheckResourceAttr(targetRes, "chap_password_wo_version", "1"),
					resource.TestCheckNoResourceAttr(targetRes, "mutual_chap_user"),
					resource.TestCheckResourceAttr(targetRes, "lun_uuids.#", "1"),
					resource.TestCheckResourceAttrPair(targetRes, "lun_uuids.0", "synology_iscsi_lun.data", "uuid"),
					resource.TestCheckResourceAttr(targetRes, "target_id", "1"),
					password(f, pass1, false),
					targetHas(f, func(tg dsmfake.ISCSITarget) error {
						if tg.AuthType != 1 || tg.User != "tfaccuser" || len(tg.LUNs) != 1 {
							return fmt.Errorf("DSM holds %+v", tg)
						}

						return nil
					}),
				),
			},
			{
				// Mutual CHAP on and a new IQN; the CHAP password stays, as its
				// version does.
				Config: targetConfig(f, fmt.Sprintf(`
  iqn                             = "%s-b"
  chap_user                       = "tfaccuser"
  chap_password_wo                = %q
  chap_password_wo_version        = 1
  mutual_chap_user                = "tfaccmutual"
  mutual_chap_password_wo         = %q
  mutual_chap_password_wo_version = 1
  lun_uuids                       = [synology_iscsi_lun.data.uuid]
`, iqn, pass2, mutual1)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(targetRes, "iqn", iqn+"-b"),
					resource.TestCheckResourceAttr(targetRes, "mutual_chap_user", "tfaccmutual"),
					resource.TestCheckResourceAttr(targetRes, "mutual_chap_password_wo_version", "1"),
					password(f, pass1, false),
					password(f, mutual1, true),
				),
			},
			{
				// A new version sends the new password.
				Config: targetConfig(f, fmt.Sprintf(`
  iqn                             = "%s-b"
  chap_user                       = "tfaccuser"
  chap_password_wo                = %q
  chap_password_wo_version        = 2
  mutual_chap_user                = "tfaccmutual"
  mutual_chap_password_wo         = %q
  mutual_chap_password_wo_version = 1
  lun_uuids                       = []
`, iqn, pass2, mutual1)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(targetRes, "chap_password_wo_version", "2"),
					resource.TestCheckResourceAttr(targetRes, "lun_uuids.#", "0"),
					password(f, pass2, false),
					targetHas(f, func(tg dsmfake.ISCSITarget) error {
						if len(tg.LUNs) != 0 {
							return fmt.Errorf("DSM still maps %v", tg.LUNs)
						}

						return nil
					}),
				),
			},
			{
				ResourceName:      targetRes,
				ImportState:       true,
				ImportStateId:     "tfacc-t",
				ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{
					"chap_password_wo_version", "mutual_chap_password_wo_version",
				},
			},
			{
				// CHAP off.
				Config: targetConfig(f, fmt.Sprintf("  iqn = %q\n", iqn)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(targetRes, "chap_user"),
					resource.TestCheckNoResourceAttr(targetRes, "chap_password_wo_version"),
					targetHas(f, func(tg dsmfake.ISCSITarget) error {
						if tg.AuthType != 0 || tg.IQN != iqn {
							return fmt.Errorf("DSM holds %+v", tg)
						}

						return nil
					}),
				),
			},
			{
				// lun_uuids unset: a mapping made in DSM shows and plans nothing.
				PreConfig: func() {
					l, _ := f.FindISCSILUN("tfacc-data")
					f.MapISCSILUN("tfacc-t", l.UUID)
				},
				Config: targetConfig(f, fmt.Sprintf("  iqn = %q\n", iqn)),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(targetRes, "lun_uuids.#", "1"),
			},
			{
				Config:          targetConfig(f, fmt.Sprintf("  iqn = %q\n", iqn)),
				ResourceName:    targetRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Unmapped before the LUN is deleted.
				Config: targetConfig(f, fmt.Sprintf("  iqn = %q\n  lun_uuids = []\n", iqn)),
			},
		},
	})
}

func TestISCSITargetInvalidConfig(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for name, tc := range map[string]struct{ body, want string }{
		"no iqn":            {`  iqn = ""`, `Invalid IQN`},
		"empty password":    {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo = \"\"\n  chap_password_wo_version = 1", `Invalid CHAP password`},
		"version only":      {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo_version = 1", `without chap_password_wo`},
		"password only":     {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo = \"" + pass1 + "\"", `Missing chap_password_wo_version`},
		"password, no user": {"  iqn = \"" + iqn + "\"\n  chap_password_wo = \"" + pass1 + "\"\n  chap_password_wo_version = 1", `without chap_user`},
		"mutual, no chap":   {"  iqn = \"" + iqn + "\"\n  mutual_chap_user = \"m\"", `Mutual CHAP needs CHAP`},
		"chap, no password": {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"", `A CHAP password is needed`},
		"long user":         {fmt.Sprintf("  iqn = %q\n  chap_user = %q", iqn, string(slices.Repeat([]byte("u"), 64))), `Invalid CHAP user name`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					PlanOnly:    true,
					Config:      acctest.FakeConfig(f, "resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n"+tc.body+"\n}\n"),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

func TestISCSITargetCHAPNeedsPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: bareTargetConfig(f, iqn)},
			{
				// Turning CHAP on without a password.
				Config:      bareTargetConfig(f, iqn, `chap_user = "u"`),
				ExpectError: regexp.MustCompile(`A CHAP password is needed`),
			},
		},
	})

	if f.Calls("SYNO.Core.ISCSI.Target.set") != 0 {
		t.Fatal("a set was sent")
	}
}

// CHAP turned off in DSM shows in the plan, which turns it on again without
// asking for a new password version.
func TestISCSITargetCHAPTurnedOffInDSM(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := bareTargetConfig(f, iqn, `chap_user = "u"`, fmt.Sprintf("chap_password_wo = %q", pass1), "chap_password_wo_version = 1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.SetISCSITargetAuth("tfacc-t", 0, "u", "") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// A target can have mutual CHAP from the start: both users and both passwords
// go out with the create.
func TestISCSITargetMutualCHAPOnCreate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{{
			Config: bareTargetConfig(f, iqn,
				`chap_user = "tfaccuser"`, fmt.Sprintf("chap_password_wo = %q", pass1), "chap_password_wo_version = 1",
				`mutual_chap_user = "tfaccmutual"`, fmt.Sprintf("mutual_chap_password_wo = %q", mutual1), "mutual_chap_password_wo_version = 1"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(targetRes, "chap_user", "tfaccuser"),
				resource.TestCheckResourceAttr(targetRes, "chap_password_wo_version", "1"),
				resource.TestCheckResourceAttr(targetRes, "mutual_chap_user", "tfaccmutual"),
				resource.TestCheckResourceAttr(targetRes, "mutual_chap_password_wo_version", "1"),
				password(f, pass1, false),
				password(f, mutual1, true),
				targetHas(f, func(tg dsmfake.ISCSITarget) error {
					if tg.AuthType != 2 || tg.User != "tfaccuser" || tg.MutualUser != "tfaccmutual" {
						return fmt.Errorf("DSM holds %+v", tg)
					}

					return nil
				}),
			),
		}},
	})

	if n := f.Calls("SYNO.Core.ISCSI.Target.set"); n != 0 {
		t.Errorf("%d set calls after the create", n)
	}
}

// DSM keeps an IQN over 128 characters and one with a space as sent.
func TestISCSITargetIQNShapes(t *testing.T) {
	t.Parallel()

	for name, q := range map[string]string{
		"129 characters": iqn + strings.Repeat("x", 129-len(iqn)),
		"a space":        "iqn.2000-01.com.example: tfacc t",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: guarded(f),
				CheckDestroy:             targetGone(f),
				Steps: []resource.TestStep{{
					Config: bareTargetConfig(f, q),
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(targetRes, "iqn", q),
						targetHas(f, func(tg dsmfake.ISCSITarget) error {
							if tg.IQN != q {
								return fmt.Errorf("DSM holds the IQN %q", tg.IQN)
							}

							return nil
						}),
					),
				}},
			})
		})
	}
}

// DSM takes a mutual CHAP password equal to the CHAP password.
func TestISCSITargetEqualCHAPPasswords(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{{
			Config: bareTargetConfig(f, iqn,
				`chap_user = "tfaccuser"`, fmt.Sprintf("chap_password_wo = %q", pass1), "chap_password_wo_version = 1",
				`mutual_chap_user = "tfaccmutual"`, fmt.Sprintf("mutual_chap_password_wo = %q", pass1), "mutual_chap_password_wo_version = 1"),
			Check: resource.ComposeAggregateTestCheckFunc(
				password(f, pass1, false),
				password(f, pass1, true),
				targetHas(f, func(tg dsmfake.ISCSITarget) error {
					if tg.AuthType != 2 {
						return fmt.Errorf("DSM holds %+v", tg)
					}

					return nil
				}),
			),
		}},
	})
}

func TestISCSITargetRenameRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: bareTargetConfig(f, iqn)},
			{
				Config:      acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t2\"\n  iqn  = %q\n}\n", iqn)),
				ExpectError: regexp.MustCompile(`Renaming an iSCSI target is not supported`),
			},
		},
	})
}

func TestISCSITargetPasswordKeptOnFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	lists := 0

	config := func(version int) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name                     = "tfacc-t"
  iqn                      = %q
  chap_user                = "u"
  chap_password_wo         = "%s%d"
  chap_password_wo_version = %d
}
`, iqn, "Tfacc-pass-", version, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: config(1), Check: password(f, "Tfacc-pass-1", false)},
			{
				PreConfig: func() { f.FailOnce("SYNO.Core.ISCSI.Target.set", 117) },
				Config:    config(2),
				ConfigPlanChecks: changedAfterPlan(func() {
					lists = f.Calls("SYNO.Core.ISCSI.Target.list")
				}),
				ExpectError: regexp.MustCompile(`The CHAP password may not have changed`),
			},
			{
				// The apply read DSM before the write and once after it: no
				// read can show whether the password changed.
				PreConfig: func() {
					if n := f.Calls("SYNO.Core.ISCSI.Target.list") - lists; n != 2 {
						t.Errorf("the failed apply listed the targets %d times, want 2", n)
					}
				},
				// The old version stayed in state, so the password is sent
				// again.
				Config: config(2),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(targetRes, "chap_password_wo_version", "2"),
					password(f, "Tfacc-pass-2", false),
				),
			},
		},
	})
}

func TestISCSITargetCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSITarget("tfacc-t", "iqn.2000-01.com.example:theirs")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      bareTargetConfig(f, iqn),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+an\s+iSCSI\s+target.*import`),
		}},
	})

	if f.Calls("SYNO.Core.ISCSI.Target.create") != 0 {
		t.Fatal("a create was sent for an existing target")
	}
}

func TestISCSITargetIQNTaken(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddISCSITarget("tfacc-other", iqn)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      bareTargetConfig(f, iqn),
			ExpectError: regexp.MustCompile(`(?s)another\s+target\s+has\s+this\s+IQN`),
		}},
	})
}

func TestISCSITargetUnknownLUN(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name      = "tfacc-t"
  iqn       = %q
  lun_uuids = ["00000000-0000-0000-0000-000000000000"]
}
`, iqn)),
			ExpectError: regexp.MustCompile(`No such iSCSI LUN`),
		}},
	})

	if f.Calls("SYNO.Core.ISCSI.Target.create") != 0 {
		t.Fatal("a create was sent with an unknown LUN")
	}
}

func TestISCSITargetUnknownLUNOnUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: bareTargetConfig(f, iqn, "lun_uuids = []")},
			{
				Config:      bareTargetConfig(f, iqn+"-b", `lun_uuids = ["00000000-0000-0000-0000-000000000000"]`),
				ExpectError: regexp.MustCompile(`No such iSCSI LUN`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.Target.set") + f.Calls("SYNO.Core.ISCSI.Target.map_lun"); n != 0 {
		t.Errorf("%d writes with an unknown LUN", n)
	}
}

func TestISCSITargetReplacedOutsideTerraform(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := bareTargetConfig(f, iqn)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.ReplaceISCSITarget("tfacc-t") },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// Gone in DSM: the next apply creates it again.
				PreConfig: func() { f.RemoveISCSITarget("tfacc-t") },
				Config:    config,
				Check:     resource.TestCheckResourceAttr(targetRes, "target_id", "1"),
			},
		},
	})
}

// What DSM holds may change between the plan and the apply: the apply then
// reads it again and writes nothing to a target it does not manage.
func TestISCSITargetChangedAfterPlan(t *testing.T) {
	t.Parallel()

	for what, tc := range map[string]struct {
		destroy bool
		change  func(*dsmfake.Fake)
		want    string
	}{
		"update of a replaced target": {false, func(f *dsmfake.Fake) { f.ReplaceISCSITarget("tfacc-t") }, `iSCSI target was replaced outside Terraform`},
		"update of a missing target":  {false, func(f *dsmfake.Fake) { f.RemoveISCSITarget("tfacc-t") }, `iSCSI target is missing on DSM`},
		"delete of a replaced target": {true, func(f *dsmfake.Fake) { f.ReplaceISCSITarget("tfacc-t") }, `iSCSI target was replaced outside Terraform`},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			config := bareTargetConfig(f, iqn+"-b")
			if tc.destroy {
				config = acctest.FakeConfig(f, "")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: bareTargetConfig(f, iqn)},
					{
						Config:           config,
						ConfigPlanChecks: changedAfterPlan(func() { tc.change(f) }),
						ExpectError:      regexp.MustCompile(tc.want),
					},
					{
						// Gone in DSM, so that the test has nothing to destroy.
						PreConfig: func() { f.RemoveISCSITarget("tfacc-t") },
						Config:    acctest.FakeConfig(f, ""),
					},
				},
			})

			if n := f.Calls("SYNO.Core.ISCSI.Target.set") + f.Calls("SYNO.Core.ISCSI.Target.delete"); n != 0 {
				t.Errorf("%d writes; the apply must write nothing", n)
			}
		})
	}
}

// Someone else creates or removes the target while it is being created.
// Nothing is saved, so the next plan creates it.
func TestISCSITargetCreateRaces(t *testing.T) {
	t.Parallel()

	const create = "SYNO.Core.ISCSI.Target.create"

	for what, tc := range map[string]struct {
		during func(*dsmfake.Fake)
		want   string
	}{
		"the name was taken meanwhile": {
			func(f *dsmfake.Fake) { f.FailOnce(create, 18990744) }, `(?s)appeared\s+in\s+DSM\s+while`,
		},
		"deleted at once": {
			func(f *dsmfake.Fake) { f.AfterISCSI(create, func() { f.RemoveISCSITarget("tfacc-t") }) },
			`the iSCSI target did not appear`,
		},
		"replaced at once": {
			func(f *dsmfake.Fake) { f.AfterISCSI(create, func() { f.ReplaceISCSITarget("tfacc-t") }) },
			`the iSCSI target did not appear`,
		},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			tc.during(f)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             targetGone(f),
				Steps: []resource.TestStep{
					{Config: bareTargetConfig(f, iqn), ExpectError: regexp.MustCompile(tc.want)},
					{
						PreConfig: func() { f.RemoveISCSITarget("tfacc-t") },
						Config:    bareTargetConfig(f, iqn),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(targetRes, plancheck.ResourceActionCreate)},
						},
					},
				},
			})
		})
	}
}

func TestISCSITargetCreateReplyLost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce("SYNO.Core.ISCSI.Target.create", 117)
	config := bareTargetConfig(f, iqn)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: config, ExpectError: regexp.MustCompile(`created, but the reply was lost`)},
			{
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(targetRes, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}

// lun_uuids is left unset, so the mapping is not managed. A LUN mapped in
// SAN Manager between plan and apply stays mapped when the apply changes
// only the IQN; a plan with nothing to do stays empty.
func TestISCSITargetUnmanagedMappingKept(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	uuid := f.AddISCSILUN("tfacc-other", "/volume1", "BLUN", gib)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: bareTargetConfig(f, iqn)},
			{
				Config:           bareTargetConfig(f, iqn),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config:           bareTargetConfig(f, iqn+"-b"),
				ConfigPlanChecks: changedAfterPlan(func() { f.MapISCSILUN("tfacc-t", uuid) }),
				Check: func(*terraform.State) error {
					tg, _ := f.FindISCSITarget("tfacc-t")
					if !slices.Contains(tg.LUNs, uuid) || f.Calls("SYNO.Core.ISCSI.Target.unmap_lun") != 0 {
						return fmt.Errorf("the unmanaged mapping was reverted: DSM's target presents %v, %d unmap_lun call(s)",
							tg.LUNs, f.Calls("SYNO.Core.ISCSI.Target.unmap_lun"))
					}

					return nil
				},
			},
		},
	})
}

// lun_uuids is left unset. A LUN that state lists but DSM deleted (refresh
// skipped, as with a saved plan or -refresh=false) does not block an
// unrelated IQN change.
func TestISCSITargetUnmanagedMappingStaleLUN(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	uuid := f.AddISCSILUN("tfacc-other", "/volume1", "BLUN", gib)
	f.AddISCSITarget("tfacc-t", iqn, uuid)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:             bareTargetConfig(f, iqn),
				ImportState:        true,
				ImportStateId:      "tfacc-t",
				ResourceName:       targetRes,
				ImportStatePersist: true,
			},
			{
				Config:           bareTargetConfig(f, iqn+"-b"),
				ConfigPlanChecks: changedAfterPlan(func() { f.RemoveISCSILUN("tfacc-other") }),
				Check:            resource.TestCheckResourceAttr(targetRes, "iqn", iqn+"-b"),
			},
		},
	})
}

// A CHAP password version unknown at plan (from another resource) is
// accepted, as ValidateConfig accepts it, and the password goes out with the
// create.
func TestISCSITargetVersionUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "v" {
  input = 1
}

resource "synology_iscsi_target" "test" {
  name                     = "tfacc-t"
  iqn                      = %q
  chap_user                = "tfaccuser"
  chap_password_wo         = %q
  chap_password_wo_version = terraform_data.v.output
}
`, iqn, pass1)),
			Check: password(f, pass1, false),
		}},
	})
}

// A managed mapping is authoritative: a LUN mapped in SAN Manager after the
// plan stops the apply instead of being unmapped unseen.
func TestISCSITargetMappingChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	other := f.AddISCSILUN("tfacc-other", "/volume1", "BLUN", gib)
	mapped := func(q string) string { return bareTargetConfig(f, q, "lun_uuids = []") }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: mapped(iqn),
				Check:  resource.TestCheckResourceAttr(targetRes, "lun_uuids.#", "0"),
			},
			{
				Config:           mapped(iqn + "-b"),
				ConfigPlanChecks: changedAfterPlan(func() { f.MapISCSILUN("tfacc-t", other) }),
				ExpectError:      regexp.MustCompile(`iSCSI target mapping changed after the plan`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.Target.unmap_lun") + f.Calls("SYNO.Core.ISCSI.Target.set"); n != 0 {
		t.Errorf("%d writes; the stale apply must write nothing", n)
	}
}

// mappedConfig is a LUN for each of names and a target that presents them all.
func mappedConfig(f *dsmfake.Fake, names ...string) string {
	var (
		luns  strings.Builder
		uuids []string
	)

	for _, name := range names {
		fmt.Fprintf(&luns, `
resource "synology_iscsi_lun" %q {
  name                = "tfacc-%s"
  location            = "/volume1"
  size_bytes          = %d
  deletion_protection = false
}
`, name, name, gib)

		uuids = append(uuids, "synology_iscsi_lun."+name+".uuid")
	}

	return acctest.FakeConfig(f, luns.String()+fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name      = "tfacc-t"
  iqn       = %q
  lun_uuids = [%s]
}
`, iqn, strings.Join(uuids, ", ")))
}

// presents checks that the target presents exactly the LUNs named names.
func presents(f *dsmfake.Fake, names ...string) resource.TestCheckFunc {
	return targetHas(f, func(tg dsmfake.ISCSITarget) error {
		var want []string

		for _, name := range names {
			l, found := f.FindISCSILUN(name)
			if !found {
				return fmt.Errorf("LUN %s is missing", name)
			}

			want = append(want, l.UUID)
		}

		slices.Sort(want)

		if !slices.Equal(tg.LUNs, want) {
			return fmt.Errorf("the target presents %v, want %v", tg.LUNs, want)
		}

		return nil
	})
}

// One apply may remove a LUN and its lun_uuids entry, or replace a LUN a target
// presents. Terraform deletes the LUN before it updates the target, which then
// finds the mapping gone with the LUN: that is not a change nobody reviewed.
func TestISCSIMappedLUNRemovedAndReplaced(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	before := ""

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: guarded(f),
		CheckDestroy:             resource.ComposeAggregateTestCheckFunc(targetGone(f), lunGone(f, "tfacc-a"), lunGone(f, "tfacc-b")),
		Steps: []resource.TestStep{
			{Config: mappedConfig(f, "a", "b"), Check: presents(f, "tfacc-a", "tfacc-b")},
			{
				Config: mappedConfig(f, "a"),
				Check:  resource.ComposeAggregateTestCheckFunc(presents(f, "tfacc-a"), lunGone(f, "tfacc-b")),
			},
			{
				PreConfig: func() {
					l, _ := f.FindISCSILUN("tfacc-a")
					before = l.UUID
				},
				Taint:  []string{"synology_iscsi_lun.a"},
				Config: mappedConfig(f, "a"),
				Check: resource.ComposeAggregateTestCheckFunc(
					presents(f, "tfacc-a"),
					resource.TestCheckResourceAttrPair(targetRes, "lun_uuids.0", "synology_iscsi_lun.a", "uuid"),
					func(*terraform.State) error {
						if l, _ := f.FindISCSILUN("tfacc-a"); l.UUID == before {
							return fmt.Errorf("the LUN was not replaced")
						}

						return nil
					},
				),
			},
		},
	})
}

// LUN writes never overlap, nor do target writes, mapping included: DSM hands
// out LUN and target ids by itself. The fake holds each write a while and
// fails the test on another write of the same kind that arrives meanwhile. No
// LUN moves from one target to another: the updates of two targets have no
// order between them, and what DSM does with a LUN mapped twice was never
// recorded.
func TestISCSIWritesSerialised(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.CheckSerialISCSIWrites()

	config := func(desc string, first, second string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_lun" "l" {
  count               = 4
  name                = "tfacc-${count.index}"
  location            = "/volume1"
  size_bytes          = %d
  description         = %q
  deletion_protection = false
}

resource "synology_iscsi_target" "t1" {
  name      = "tfacc-t1"
  iqn       = "%s-1"
  lun_uuids = [%s]
}

resource "synology_iscsi_target" "t2" {
  name      = "tfacc-t2"
  iqn       = "%s-2"
  lun_uuids = [%s]
}
`, gib, desc, iqn, first, iqn, second))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("one", `synology_iscsi_lun.l[0].uuid, synology_iscsi_lun.l[1].uuid`, `synology_iscsi_lun.l[2].uuid`)},
			{
				Config: config("two", `synology_iscsi_lun.l[0].uuid`, `synology_iscsi_lun.l[2].uuid, synology_iscsi_lun.l[3].uuid`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_target.t1", "lun_uuids.#", "1"),
					resource.TestCheckResourceAttr("synology_iscsi_target.t2", "lun_uuids.#", "2"),
				),
			},
			// Both targets unmap in one apply and no LUN changes, so the two unmaps can only
			// meet each other.
			{
				Config: config("two", ``, `synology_iscsi_lun.l[2].uuid`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_iscsi_target.t1", "lun_uuids.#", "0"),
					resource.TestCheckResourceAttr("synology_iscsi_target.t2", "lun_uuids.#", "1"),
				),
			},
		},
	})

	for _, name := range []string{"tfacc-0", "tfacc-1", "tfacc-2", "tfacc-3"} {
		if _, found := f.FindISCSILUN(name); found {
			t.Errorf("LUN %s is left after destroy", name)
		}
	}
}
