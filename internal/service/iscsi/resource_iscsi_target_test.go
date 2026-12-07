package iscsi_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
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
		"spaced iqn":        {`  iqn = "iqn.2000-01.com.example: x"`, `Invalid IQN`},
		"short password":    {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo = \"short\"\n  chap_password_wo_version = 1", `Invalid CHAP password`},
		"version only":      {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo_version = 1", `without chap_password_wo`},
		"password only":     {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo = \"" + pass1 + "\"", `Missing chap_password_wo_version`},
		"password, no user": {"  iqn = \"" + iqn + "\"\n  chap_password_wo = \"" + pass1 + "\"\n  chap_password_wo_version = 1", `without chap_user`},
		"mutual, no chap":   {"  iqn = \"" + iqn + "\"\n  mutual_chap_user = \"m\"", `Mutual CHAP needs CHAP`},
		"same passwords": {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"\n  chap_password_wo = \"" + pass1 + "\"\n  chap_password_wo_version = 1\n" +
			"  mutual_chap_user = \"m\"\n  mutual_chap_password_wo = \"" + pass1 + "\"\n  mutual_chap_password_wo_version = 1", `repeats the CHAP password`},
		"chap, no password": {"  iqn = \"" + iqn + "\"\n  chap_user = \"u\"", `A CHAP password is needed`},
		"long user":         {fmt.Sprintf("  iqn = %q\n  chap_user = %q", iqn, string(slices.Repeat([]byte("u"), 65))), `Invalid CHAP user name`},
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

func TestISCSITargetCHAPNeedsNewVersion(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn = %q\n}\n", iqn))},
			{
				// Turning CHAP on with a version the state already had.
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name = "tfacc-t"
  iqn  = %q
  chap_user = "u"
}
`, iqn)),
				ExpectError: regexp.MustCompile(`A CHAP password is needed`),
			},
		},
	})

	if f.Calls("SYNO.Core.ISCSI.Target.set") != 0 {
		t.Fatal("a set was sent")
	}
}

func TestISCSITargetPasswordKeptOnFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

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
				PreConfig:   func() { f.FailOnce("SYNO.Core.ISCSI.Target.set", 117) },
				Config:      config(2),
				ExpectError: regexp.MustCompile(`The CHAP password may not have changed`),
			},
			{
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
			Config:      acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn = %q\n}\n", iqn)),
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
			Config:      acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn = %q\n}\n", iqn)),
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

func TestISCSITargetReplacedAndSessions(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn = %q\n}\n", iqn))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             targetGone(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// An initiator is connected: destroy is refused.
				PreConfig:   func() { f.SetISCSITargetSessions("tfacc-t", 1) },
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`An initiator is connected`),
			},
			{
				PreConfig: func() {
					f.SetISCSITargetSessions("tfacc-t", 0)
					f.ReplaceISCSITarget("tfacc-t")
				},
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

func TestISCSITargetCreateReplyLost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce("SYNO.Core.ISCSI.Target.create", 117)
	config := acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn = %q\n}\n", iqn))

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

// mapInDSM is a pre-apply plan check that changes DSM after the plan is
// saved and before it is applied, as someone working in SAN Manager would.
type mapInDSM struct {
	f      *dsmfake.Fake
	target string
	uuid   *string
}

func (m mapInDSM) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	m.f.MapISCSILUN(m.target, *m.uuid)
}

type removeLUN struct {
	f    *dsmfake.Fake
	name string
}

func (m removeLUN) CheckPlan(_ context.Context, _ plancheck.CheckPlanRequest, _ *plancheck.CheckPlanResponse) {
	m.f.RemoveISCSILUN(m.name)
}

func unmanagedTargetConfig(f *dsmfake.Fake, q string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name = \"tfacc-t\"\n  iqn  = %q\n}\n", q))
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
			{Config: unmanagedTargetConfig(f, iqn)},
			{
				Config:           unmanagedTargetConfig(f, iqn),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
			{
				Config: unmanagedTargetConfig(f, iqn+"-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{mapInDSM{f: f, target: "tfacc-t", uuid: &uuid}},
				},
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
				Config:             unmanagedTargetConfig(f, iqn),
				ImportState:        true,
				ImportStateId:      "tfacc-t",
				ResourceName:       targetRes,
				ImportStatePersist: true,
			},
			{
				Config: unmanagedTargetConfig(f, iqn+"-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{removeLUN{f: f, name: "tfacc-other"}},
				},
				Check: resource.TestCheckResourceAttr(targetRes, "iqn", iqn+"-b"),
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

// A CHAP user turned on with a version unknown at plan that turns out to be
// the one state holds would send no password, so the apply refuses it before
// any write. Here CHAP was turned off in DSM, which keeps the version in
// state. Terraform plans again at apply with the version known, so the
// plan-time check refuses it there and Update never runs; Update repeats the
// check, which refuses it when the plan-time one does not.
func TestISCSITargetCHAPVersionUnknownAtPlanUnchanged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	sets := 0

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_target" "test" {
  name                     = "tfacc-t"
  iqn                      = %q
  chap_user                = "tfaccuser"
  chap_password_wo         = %q
  chap_password_wo_version = 1
}
`, iqn, pass1)),
				Check: func(*terraform.State) error {
					sets = f.Calls("SYNO.Core.ISCSI.Target.set")
					return nil
				},
			},
			{
				PreConfig: func() { f.TurnOffISCSITargetCHAP("tfacc-t") },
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
				ExpectError: regexp.MustCompile(`A CHAP password is needed`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.Target.set"); n != sets {
		t.Errorf("%d set calls after CHAP was turned off in DSM; the refused update must write nothing", n-sets)
	}
}

// A managed mapping is authoritative: a LUN mapped in SAN Manager after the
// plan stops the apply instead of being unmapped unseen.
func TestISCSITargetMappingChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	other := f.AddISCSILUN("tfacc-other", "/volume1", "BLUN", gib)
	mapped := func(q string) string {
		return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_iscsi_target\" \"test\" {\n  name      = \"tfacc-t\"\n  iqn       = %q\n  lun_uuids = []\n}\n", q))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: mapped(iqn),
				Check:  resource.TestCheckResourceAttr(targetRes, "lun_uuids.#", "0"),
			},
			{
				Config: mapped(iqn + "-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{mapInDSM{f: f, target: "tfacc-t", uuid: &other}},
				},
				ExpectError: regexp.MustCompile(`iSCSI target mapping changed after the plan`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.ISCSI.Target.unmap_lun") + f.Calls("SYNO.Core.ISCSI.Target.set"); n != 0 {
		t.Errorf("%d writes; the stale apply must write nothing", n)
	}
}

// LUN writes never overlap, nor do target writes, mapping included: DSM hands
// out LUN and target ids by itself. The fake holds each write a while and
// fails the test on another write of the same kind that arrives meanwhile.
func TestISCSIWritesSerialised(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.CheckSerialISCSIWrites()

	config := func(desc string, first, second string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_iscsi_lun" "l" {
  count               = 3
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
				Config: config("two", `synology_iscsi_lun.l[0].uuid`, `synology_iscsi_lun.l[1].uuid, synology_iscsi_lun.l[2].uuid`),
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

	for _, name := range []string{"tfacc-0", "tfacc-1", "tfacc-2"} {
		if _, found := f.FindISCSILUN(name); found {
			t.Errorf("LUN %s is left after destroy", name)
		}
	}
}
