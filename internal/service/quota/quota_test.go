package quota_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func newFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{
		{"name": "media", "vol_path": "/volume1", "uuid": "u-1", "desc": ""},
		{"name": "other", "vol_path": "/volume1", "uuid": "u-2", "desc": ""},
	}
	f.Users = append(f.Users, map[string]any{"name": "tfacc-alice", "uid": 1030})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-team", "gid": 65537})

	return f
}

func quotaConfig(f *dsmfake.Fake, kind, name string, limit int) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_quota_%s" "test" {
  %s    = %q
  share    = "media"
  limit_mb = %d
}
`, kind, kind, name, limit))
}

func dsmQuota(f *dsmfake.Fake, kind, name, share string, want int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Quota(kind, name, share); got != want {
			return fmt.Errorf("DSM holds a %s quota of %d MB for %s on %s, want %d", kind, got, name, share, want)
		}

		return nil
	}
}

func TestQuotaLifecycle(t *testing.T) {
	t.Parallel()

	for kind, name := range map[string]string{"user": "tfacc-alice", "group": "tfacc-team"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			r := "synology_quota_" + kind + ".test"

			// Another shared folder's quota is merged with, never touched.
			f.SetQuota(kind, name, "other", 99)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy: resource.ComposeAggregateTestCheckFunc(
					dsmQuota(f, kind, name, "media", 0),
					dsmQuota(f, kind, name, "other", 99),
				),
				Steps: []resource.TestStep{
					{
						Config: quotaConfig(f, kind, name, 1024),
						Check: resource.ComposeAggregateTestCheckFunc(
							dsmQuota(f, kind, name, "media", 1024),
							resource.TestCheckResourceAttr(r, "id", name+":media"),
							resource.TestCheckResourceAttr(r, "share_uuid", "u-1"),
							resource.TestCheckResourceAttr(r, "limit_mb", "1024"),
						),
					},
					{
						Config: quotaConfig(f, kind, name, 2048),
						Check:  dsmQuota(f, kind, name, "media", 2048),
					},
					{
						ResourceName:      r,
						ImportState:       true,
						ImportStateId:     name + ":media",
						ImportStateVerify: true,
					},
					{
						Config:          quotaConfig(f, kind, name, 2048),
						ResourceName:    r,
						ImportState:     true,
						ImportStateKind: resource.ImportBlockWithResourceIdentity,
					},
					{
						// Removed in DSM: the next plan sets it again.
						PreConfig:          func() { f.SetQuota(kind, name, "media", 0) },
						Config:             quotaConfig(f, kind, name, 2048),
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
				},
			})
		})
	}
}

func TestQuotaNeverAdopts(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetQuota("user", "tfacc-alice", "media", 500)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      quotaConfig(f, "user", "tfacc-alice", 1024),
			ExpectError: regexp.MustCompile(`Quota already set`),
		}},
	})

	if f.Quota("user", "tfacc-alice", "media") != 500 {
		t.Fatal("an existing quota was overwritten")
	}
}

func TestQuotaRefusals(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		kind, name string
		limit      int
		want       string
	}{
		"no limit":      {"user", "tfacc-alice", 0, `Invalid quota`},
		"missing user":  {"user", "tfacc-nobody", 10, `No such user`},
		"missing group": {"group", "tfacc-nogroup", 10, `No such group`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      quotaConfig(f, c.kind, c.name, c.limit),
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if n := f.Calls("SYNO.Core.Quota.set"); n != 0 {
				t.Fatalf("set sent %d times for a refused quota", n)
			}
		})
	}
}

// The account the provider signs in with takes a quota like any other user.
func TestQuotaSignInAccount(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmQuota(f, "user", f.Username, "media", 0),
		Steps: []resource.TestStep{{
			Config: quotaConfig(f, "user", f.Username, 1024),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmQuota(f, "user", f.Username, "media", 1024),
				resource.TestCheckResourceAttr("synology_quota_user.test", "limit_mb", "1024"),
			),
		}},
	})
}

// A shared folder DSM lists without a quota row, such as one on an ext4
// volume, is refused: a quota on it would never read back.
func TestQuotaNotListed(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.UnlistQuotas("media")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      quotaConfig(f, "user", "tfacc-alice", 10),
			ExpectError: regexp.MustCompile(`Quota not available on this shared folder`),
		}},
	})

	if n := f.Calls("SYNO.Core.Quota.set"); n != 0 {
		t.Fatalf("set sent %d times for a refused quota", n)
	}
}

func TestQuotaMissingShare(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_quota_user" "test" {
  user     = "tfacc-alice"
  share    = "nothere"
  limit_mb = 10
}
`),
			ExpectError: regexp.MustCompile(`No such shared folder`),
		}},
	})
}

// A quota whose shared folder is missing stays; a quota whose user is deleted
// leaves state.
func TestQuotaPrincipalOrShareGone(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	config := quotaConfig(f, "user", "tfacc-alice", 100)

	var removed map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { removed = f.RemoveShare("media") },
				Config:    config,
				PlanOnly:  true,
			},
			{
				PreConfig: func() {
					f.AddShare(removed)
					f.RemoveUser("tfacc-alice")
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestQuotaImportID(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
import {
  to = synology_quota_user.test
  id = "tfacc-alice"
}

resource "synology_quota_user" "test" {
  user     = "tfacc-alice"
  share    = "media"
  limit_mb = 10
}
`),
			ExpectError: regexp.MustCompile(`Invalid import ID`),
		}},
	})
}

func TestQuotaDataSources(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetQuota("user", "tfacc-alice", "media", 300)
	f.SetQuota("group", "tfacc-team", "other", 700)

	u, g := "data.synology_quota_user.alice", "data.synology_quota_group.team"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_quota_user" "alice" {
  user = "tfacc-alice"
}

data "synology_quota_group" "team" {
  group = "tfacc-team"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(u, "quotas.#", "2"),
					resource.TestCheckResourceAttr(u, "quotas.0.volume", "/volume1"),
					resource.TestCheckResourceAttr(u, "quotas.0.share", "media"),
					resource.TestCheckResourceAttr(u, "quotas.0.limit_mb", "300"),
					resource.TestCheckResourceAttr(u, "quotas.0.group_limit_mb", "0"),
					resource.TestCheckResourceAttr(u, "quotas.0.used_mb", "0"),
					resource.TestCheckResourceAttr(u, "quotas.0.quota_status", "v2"),
					resource.TestCheckResourceAttr(g, "quotas.1.share", "other"),
					resource.TestCheckResourceAttr(g, "quotas.1.limit_mb", "700"),
					resource.TestCheckNoResourceAttr(g, "quotas.1.used_mb"),
					resource.TestCheckNoResourceAttr(g, "quotas.1.group_limit_mb"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
data "synology_quota_user" "none" {
  user = "tfacc-nobody"
}
`),
				ExpectError: regexp.MustCompile(`no such user, group or shared`),
			},
		},
	})
}

// A set whose reply is lost but that took effect warns; one DSM acknowledges
// but never applies fails; neither is sent again.
func TestQuotaUncertainWrites(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		inject func(*dsmfake.Fake)
		want   string
	}{
		"lost reply": {func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.Quota.set", 117) }, ``},
		"ignored":    {func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.Quota.set") }, `DSM accepted the change, but did not show it`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			step := resource.TestStep{PreConfig: func() { c.inject(f) }, Config: quotaConfig(f, "user", "tfacc-alice", 100)}

			if c.want != "" {
				step.ExpectError = regexp.MustCompile(c.want)
			} else {
				step.Check = dsmQuota(f, "user", "tfacc-alice", "media", 100)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step},
			})

			// The write, and the destroy when the quota reached state.
			if n := f.Calls("SYNO.Core.Quota.set"); n > 2 {
				t.Errorf("set sent %d times; a write is never sent again", n)
			}
		})
	}
}

// A shared folder recreated between the plan and the apply keeps its quota:
// an update is refused, and a destroy leaves it as it is.
func TestQuotaShareReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		// config is the second step's: another limit, or nothing.
		config func(*dsmfake.Fake) string
		want   *regexp.Regexp
	}{
		"update": {
			func(f *dsmfake.Fake) string { return quotaConfig(f, "user", "tfacc-alice", 200) },
			regexp.MustCompile(`Shared folder is gone or was replaced`),
		},
		"destroy": {func(f *dsmfake.Fake) string { return acctest.FakeConfig(f, "") }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: quotaConfig(f, "user", "tfacc-alice", 100)},
					{
						Config: c.config(f),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.ReplaceShare("media") })},
						},
						ExpectError: c.want,
					},
				},
			})

			if n := f.Calls("SYNO.Core.Quota.set"); n != 1 {
				t.Errorf("set sent %d times, want 1 (the create)", n)
			}
		})
	}
}

// A quota on a shared folder recreated outside Terraform leaves state, and
// the next apply sets it on the new folder.
func TestQuotaRecreatedShare(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	config := quotaConfig(f, "user", "tfacc-alice", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmQuota(f, "user", "tfacc-alice", "media", 0),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.ReplaceShare("media")
					f.SetQuota("user", "tfacc-alice", "media", 0)
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmQuota(f, "user", "tfacc-alice", "media", 100),
					resource.TestCheckResourceAttr("synology_quota_user.test", "share_uuid", "uuid-0001"),
				),
			},
		},
	})
}
