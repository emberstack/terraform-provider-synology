package nfsprivilege_test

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
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "u-1"}}

	return f
}

func config(f *dsmfake.Fake, rules string) string {
	return acctest.FakeConfig(f, `
resource "synology_share_nfs_privileges" "test" {
  share = "media"
  rules = [`+rules+`]
}
`)
}

const twoRules = `
    {
      client = "192.0.2.0/24"
      access = "read_write"
    },
    {
      client                    = "*.example.com"
      access                    = "read_only"
      squash                    = "all_to_guest"
      async                     = false
      allow_nonprivileged_ports = true
      cross_mount               = true
      security                  = ["sys", "krb5p"]
    },
`

// dsmRules checks DSM's rules, in order, as client:privilege:squash.
func dsmRules(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		rules := f.NFSRules("media")

		got := make([]string, 0, len(rules))
		for _, r := range rules {
			got = append(got, fmt.Sprintf("%v:%v:%v", r["client"], r["privilege"], r["root_squash"]))
		}

		if fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM holds rules %v, want %v", got, want)
		}

		return nil
	}
}

func TestShareNFSPrivilegesLifecycle(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	r := "synology_share_nfs_privileges.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if rules := f.NFSRules("media"); len(rules) != 0 {
				return fmt.Errorf("destroy left rules %v", rules)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: config(f, twoRules),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRules(f, "192.0.2.0/24:rw:root", "*.example.com:ro:all_guest"),
					resource.TestCheckResourceAttr(r, "id", "media"),
					resource.TestCheckResourceAttr(r, "share_uuid", "u-1"),
					resource.TestCheckResourceAttr(r, "rules.0.squash", "none"),
					resource.TestCheckResourceAttr(r, "rules.0.async", "true"),
					resource.TestCheckResourceAttr(r, "rules.0.security.#", "1"),
					resource.TestCheckResourceAttr(r, "rules.1.security.#", "2"),
					resource.TestCheckResourceAttr(r, "rules.1.cross_mount", "true"),
					func(*terraform.State) error {
						rule := f.NFSRules("media")[1]
						flavor := rule["security_flavor"].(map[string]any)
						if rule["async"] != false || rule["insecure"] != true || rule["crossmnt"] != true ||
							flavor["sys"] != true || flavor["kerberos_privacy"] != true || flavor["kerberos"] != false {
							return fmt.Errorf("DSM holds %v", rule)
						}
						return nil
					},
				),
			},
			{
				// Reordered and changed: DSM gets the whole list in order.
				Config: config(f, `
    {
      client = "*.example.com"
      access = "read_write"
      squash = "root_to_admin"
    },
    {
      client = "192.0.2.0/24"
      access = "read_write"
    },
`),
				Check: dsmRules(f, "*.example.com:rw:admin", "192.0.2.0/24:rw:root"),
			},
			{
				ResourceName:      r,
				ImportState:       true,
				ImportStateId:     "media",
				ImportStateVerify: true,
			},
			{
				Config: config(f, ``),
				Check:  dsmRules(f),
			},
			{
				Config:          config(f, ``),
				ResourceName:    r,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{Config: config(f, twoRules)},
		},
	})
}

func TestShareNFSPrivilegesNeverAdopts(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetNFSRules("media", []map[string]any{{
		"client": "198.51.100.7", "privilege": "rw", "root_squash": "root", "async": true, "insecure": false, "crossmnt": false,
		"security_flavor": map[string]any{"sys": true, "kerberos": false, "kerberos_integrity": false, "kerberos_privacy": false},
	}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, twoRules),
			ExpectError: regexp.MustCompile(`Shared folder already has NFS rules`),
		}},
	})

	if f.NFSSaves() != 0 {
		t.Fatal("rules were written over existing ones")
	}
}

// Rules someone set in DSM are never adopted, also when the configuration
// lists exactly them: destroying the resource would then remove rules
// Terraform never wrote, ending NFS access.
func TestShareNFSPrivilegesNeverAdoptsIdenticalRules(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetNFSRules("media", []map[string]any{{
		"client": "198.51.100.7", "privilege": "rw", "root_squash": "root", "async": true, "insecure": false, "crossmnt": false,
		"security_flavor": map[string]any{"sys": true, "kerberos": false, "kerberos_integrity": false, "kerberos_privacy": false},
	}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, `{
      client = "198.51.100.7"
      access = "read_write"
    }`),
			ExpectError: regexp.MustCompile(`(?s)Shared folder already has NFS rules.*import block`),
		}},
	})

	if rules := f.NFSRules("media"); len(rules) != 1 {
		t.Errorf("DSM holds %d rules, want the 1 it had before Terraform", len(rules))
	}

	if f.NFSSaves() != 0 {
		t.Errorf("%d saves; rules DSM already had were written", f.NFSSaves())
	}
}

// DSM keeps the same client twice, in order: so does the resource.
func TestShareNFSPrivilegesSameClientTwice(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	r := "synology_share_nfs_privileges.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, `
    {
      client = "host.example.com"
      access = "read_only"
    },
    {
      client = "HOST.example.com"
      access = "read_write"
    },
    {
      client = "host.example.com"
      access = "read_only"
    },
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRules(f, "host.example.com:ro:root", "HOST.example.com:rw:root", "host.example.com:ro:root"),
					resource.TestCheckResourceAttr(r, "rules.#", "3"),
				),
			},
			{
				ResourceName:      r,
				ImportState:       true,
				ImportStateId:     "media",
				ImportStateVerify: true,
			},
		},
	})
}

// An IPv4 address with a wildcard is stored and compared as configured.
func TestShareNFSPrivilegesIPv4Wildcard(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	r := "synology_share_nfs_privileges.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, `
    {
      client = "192.0.2.*"
      access = "read_write"
    },
    {
      client = "192.0.2.?"
      access = "read_only"
    },
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmRules(f, "192.0.2.*:rw:root", "192.0.2.?:ro:root"),
					resource.TestCheckResourceAttr(r, "rules.0.client", "192.0.2.*"),
					resource.TestCheckResourceAttr(r, "rules.1.client", "192.0.2.?"),
				),
			},
			{
				ResourceName:      r,
				ImportState:       true,
				ImportStateId:     "media",
				ImportStateVerify: true,
			},
		},
	})
}

func TestShareNFSPrivilegesValidation(t *testing.T) {
	t.Parallel()

	for rules, want := range map[string]string{
		`{ client = "a b", access = "read_write" }`:                   `space,[[:space:]]+which[[:space:]]+DSM[[:space:]]+does[[:space:]]+not[[:space:]]+accept`,
		`{ client = "192.0.2.0/", access = "read_write" }`:            `end[[:space:]]+in[[:space:]]+a[[:space:]]+slash`,
		`{ client = "192.0.2.0/99", access = "read_write" }`:          `prefix[[:space:]]+length[[:space:]]+or[[:space:]]+netmask`,
		`{ client = "*", access = "rw" }`:                             `Invalid access`,
		`{ client = "*", access = "read_only", squash = "root" }`:     `Invalid squash`,
		`{ client = "*", access = "read_only", security = ["ntlm"] }`: `Invalid security flavour`,
		`{ client = "*", access = "read_only", security = [] }`:       `No security flavour`,
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      config(f, rules),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(want),
				}},
			})
		})
	}
}

// A shared folder recreated between the plan and the apply keeps its rules:
// an update is refused, and a destroy leaves them as they are.
func TestShareNFSPrivilegesShareReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		// config is the second step's: a change of the rules, or nothing.
		config func(*dsmfake.Fake) string
		want   *regexp.Regexp
	}{
		"update": {
			func(f *dsmfake.Fake) string { return config(f, `{ client = "*", access = "read_only" }`) },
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
					{Config: config(f, twoRules)},
					{
						Config: c.config(f),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.ReplaceShare("media") })},
						},
						ExpectError: c.want,
					},
				},
			})

			if n := f.NFSSaves(); n != 1 {
				t.Errorf("%d saves, want 1 (the create)", n)
			}
		})
	}
}

// Rules seen before stay while the shared folder is missing; when the folder
// is recreated, they leave state and the next apply writes them again.
func TestShareNFSPrivilegesMissingAndRecreatedShare(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	var removed map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, twoRules)},
			{
				PreConfig: func() { removed = f.RemoveShare("media") },
				Config:    config(f, twoRules),
				PlanOnly:  true,
			},
			{
				PreConfig: func() {
					f.AddShare(removed)
					f.ReplaceShare("media")
					f.SetNFSRules("media", nil)
				},
				Config: config(f, twoRules),
				Check:  dsmRules(f, "192.0.2.0/24:rw:root", "*.example.com:ro:all_guest"),
			},
		},
	})
}

func TestShareNFSPrivilegesMissingShare(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, twoRules),
			ExpectError: regexp.MustCompile(`No such shared folder`),
		}},
	})
}

func TestShareNFSPrivilegesDataSource(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetNFSRules("media", []map[string]any{{
		"client": "198.51.100.7", "privilege": "ro", "root_squash": "all_admin", "async": false, "insecure": true, "crossmnt": true,
		"security_flavor": map[string]any{"sys": false, "kerberos": true, "kerberos_integrity": true, "kerberos_privacy": false},
	}})

	ds := "data.synology_share_nfs_privileges.media"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_nfs_privileges" "media" {
  share = "media"
}
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "rules.#", "1"),
					resource.TestCheckResourceAttr(ds, "rules.0.client", "198.51.100.7"),
					resource.TestCheckResourceAttr(ds, "rules.0.access", "read_only"),
					resource.TestCheckResourceAttr(ds, "rules.0.squash", "all_to_admin"),
					resource.TestCheckResourceAttr(ds, "rules.0.async", "false"),
					resource.TestCheckResourceAttr(ds, "rules.0.allow_nonprivileged_ports", "true"),
					resource.TestCheckResourceAttr(ds, "rules.0.cross_mount", "true"),
					resource.TestCheckTypeSetElemAttr(ds, "rules.0.security.*", "krb5"),
					resource.TestCheckTypeSetElemAttr(ds, "rules.0.security.*", "krb5i"),
					resource.TestCheckResourceAttr(ds, "rules.0.security.#", "2"),
				),
			},
			{
				Config: acctest.FakeConfig(f, `
data "synology_share_nfs_privileges" "none" {
  share = "nothere"
}
`),
				ExpectError: regexp.MustCompile(`no such[[:space:]]+shared[[:space:]]+folder`),
			},
		},
	})
}

// Rules changed in DSM between the refresh and the apply are not overwritten.
func TestShareNFSPrivilegesChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, twoRules)},
			{
				// The refresh reads the rules; the update's own read sees
				// someone else's.
				PreConfig: func() {
					f.SetNFSRulesAfterLoads(1, "media", []map[string]any{{
						"client": "198.51.100.9", "privilege": "rw", "root_squash": "root", "async": true, "insecure": false, "crossmnt": false,
						"security_flavor": map[string]any{"sys": true, "kerberos": false, "kerberos_integrity": false, "kerberos_privacy": false},
					}})
				},
				Config:      config(f, `{ client = "*", access = "read_only" }`),
				ExpectError: regexp.MustCompile(`NFS rules changed after the plan`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.FileServ.NFS.SharePrivilege.save"); n != 2 {
		t.Errorf("save sent %d times, want 2 (the create and the destroy)", n)
	}
}

// A save whose reply is lost but that took effect warns; one DSM acknowledges
// but never applies fails.
func TestShareNFSPrivilegesUncertainWrites(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		inject func(*dsmfake.Fake)
		want   string
	}{
		"lost reply": {func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.FileServ.NFS.SharePrivilege.save", 117) }, ``},
		"ignored": {func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.FileServ.NFS.SharePrivilege.save") },
			`DSM accepted the change, but did not show it`},
		"refused": {func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.FileServ.NFS.SharePrivilege.save", 2371) },
			`not supported on a shared folder that is a mount point`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			step := resource.TestStep{PreConfig: func() { c.inject(f) }, Config: config(f, twoRules)}

			if c.want != "" {
				step.ExpectError = regexp.MustCompile(c.want)
			} else {
				step.Check = dsmRules(f, "192.0.2.0/24:rw:root", "*.example.com:ro:all_guest")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step},
			})

			// State follows DSM after a failed write, so the destroy saves
			// once more.
			if n := f.Calls("SYNO.Core.FileServ.NFS.SharePrivilege.save"); n != 2 {
				t.Errorf("save sent %d times, want 2 (the write, never again, and the destroy)", n)
			}
		})
	}
}

// Rules, or values in them, that are unknown until apply skip the checks
// that need them; the plan goes through.
func TestShareNFSPrivilegesValidationWithUnknownValues(t *testing.T) {
	t.Parallel()

	for name, rules := range map[string]string{
		"unknown flavour": `[for s in [terraform_data.x.output] : { client = "192.0.2.0/24", access = "read_only", security = [s] }]`,
		"unknown client":  `[for s in [terraform_data.x.output] : { client = s, access = "read_only" }]`,
		"unknown list":    `[for i in range(length(terraform_data.x.output)) : { client = "192.0.2.${i}", access = "read_only" }]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "x" {
  input = "sys"
}

resource "synology_share_nfs_privileges" "test" {
  share = "media"
  rules = %s
}
`, rules)),
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				}},
			})
		})
	}
}
