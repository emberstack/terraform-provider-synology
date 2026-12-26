package acl_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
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
	f.Users = append(f.Users, map[string]any{"name": "tfacc-alice", "uid": 1030})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-team", "gid": 65537})
	f.AddFolder("/media/films")

	return f
}

func aclConfig(f *dsmfake.Fake, inherit bool, entries string) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_acl" "test" {
  path           = "/media/films"
  inherit_parent = %t
  entries        = [%s]
}
`, inherit, entries))
}

const aliceRead = `
    {
      principal_type = "user"
      principal      = "tfacc-alice"
      type           = "allow"
      permissions    = ["read_data", "read_attr", "read_ext_attr", "read_perm", "exe_file"]
    },
`

const twoEntries = `
    {
      principal_type = "group"
      principal      = "tfacc-team"
      type           = "deny"
      permissions    = ["delete", "delete_sub"]
      applies_to     = ["child_files"]
      no_propagate   = true
    },
    {
      principal_type = "everyone"
      type           = "allow"
      permissions    = ["read_data"]
    },
`

// dsmACL checks the explicit entries DSM holds, as type:name:kind, and
// whether the path inherits.
func dsmACL(f *dsmfake.Fake, inherit bool, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		entries, inherited := f.ACLExplicit("/media/films")

		got := make([]string, 0, len(entries))
		for _, e := range entries {
			got = append(got, fmt.Sprintf("%v:%v:%v", e["owner_type"], e["owner_name"], e["permission_type"]))
		}

		if fmt.Sprint(got) != fmt.Sprint(want) || inherited != inherit {
			return fmt.Errorf("DSM holds %v, inherit %t; want %v, inherit %t", got, inherited, want, inherit)
		}

		return nil
	}
}

// entry is an explicit entry as DSM lists it, with the given permissions.
func entry(ownerType, name, kind string, perms ...string) map[string]any {
	perm := map[string]any{}
	for _, p := range []string{
		"read_data", "write_data", "exe_file", "append_data", "delete", "delete_sub", "read_attr", "write_attr",
		"read_ext_attr", "write_ext_attr", "read_perm", "change_perm", "take_ownership",
	} {
		perm[p] = slices.Contains(perms, p)
	}

	return map[string]any{
		"owner_type": ownerType, "owner_name": name, "owner_id": 1000, "permission_type": kind, "permission": perm,
		"inherit": map[string]any{"child_files": true, "child_folders": true, "this_folder": true, "all_descendants": true},
	}
}

func TestACLLifecycle(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	r := "synology_acl.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: aclConfig(f, true, aliceRead),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmACL(f, true, "user:tfacc-alice:allow"),
					resource.TestCheckResourceAttr(r, "id", "/media/films"),
					resource.TestCheckResourceAttr(r, "real_path", "/volume1/media/films"),
					resource.TestCheckResourceAttr(r, "share_uuid", "u-1"),
					resource.TestCheckResourceAttr(r, "entries.0.applies_to.#", "3"),
					resource.TestCheckResourceAttr(r, "entries.0.no_propagate", "false"),
					resource.TestCheckResourceAttr(r, "entries.0.permissions.#", "5"),
					func(*terraform.State) error {
						entries, _ := f.ACLExplicit("/media/films")
						perm := entries[0]["permission"].(map[string]any)
						inherit := entries[0]["inherit"].(map[string]any)
						if perm["read_data"] != true || perm["write_data"] != false || inherit["all_descendants"] != true || len(perm) != 13 {
							return fmt.Errorf("DSM holds %v", entries[0])
						}
						return nil
					},
				),
			},
			{
				Config: aclConfig(f, false, twoEntries),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmACL(f, false, "group:tfacc-team:deny", "everyone:Everyone:allow"),
					resource.TestCheckNoResourceAttr(r, "entries.1.principal"),
					func(*terraform.State) error {
						entries, _ := f.ACLExplicit("/media/films")
						inherit := entries[0]["inherit"].(map[string]any)
						if inherit["child_files"] != true || inherit["this_folder"] != false || inherit["all_descendants"] != false {
							return fmt.Errorf("DSM holds %v", entries[0])
						}
						return nil
					},
				),
			},
			{
				ResourceName:      r,
				ImportState:       true,
				ImportStateId:     "/media/films",
				ImportStateVerify: true,
			},
			{
				Config:          aclConfig(f, false, twoEntries),
				ResourceName:    r,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// DSM lists the entries in another order: no diff.
				PreConfig: func() {
					entries, inherited := f.ACLExplicit("/media/films")
					f.SetACL("/media/films", inherited, []map[string]any{entries[1], entries[0]})
				},
				Config:   aclConfig(f, false, twoEntries),
				PlanOnly: true,
			},
		},
	})

	// Destroy forgets the ACL and leaves DSM as it is.
	if entries, _ := f.ACLExplicit("/media/films"); len(entries) != 2 {
		t.Errorf("destroy changed DSM's entries to %v", entries)
	}

	if f.ACLSets() != 2 || !f.ACLTasksStopped() {
		t.Errorf("%d ACL writes, tasks all stopped %t; want 2, each task ended once finished", f.ACLSets(), f.ACLTasksStopped())
	}
}

func TestACLNeverAdopts(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetACL("/media/films", true, []map[string]any{entry("group", "tfacc-team", "allow", "read_data")})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      aclConfig(f, true, aliceRead),
			ExpectError: regexp.MustCompile(`already has explicit ACL entries`),
		}},
	})

	if f.ACLSets() != 0 {
		t.Fatal("an ACL was written over existing entries")
	}
}

// A tainted ACL, such as one whose create did not read back in time, is
// replaced by the next apply: destroying only forgets it, so the new create
// finds the entries and inheritance the old one wrote, and writes nothing.
func TestACLTaintedIsReplaced(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetACL("/media/films", false, nil)

	config := aclConfig(f, false, aliceRead)

	var writes int

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: func(*terraform.State) error {
					writes = f.ACLSets()
					return nil
				},
			},
			{
				Config: config,
				Taint:  []string{"synology_acl.test"},
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("synology_acl.test", plancheck.ResourceActionReplace)},
				},
				Check: resource.TestCheckResourceAttr("synology_acl.test", "inherit_parent", "false"),
			},
		},
	})

	if f.ACLSets() != writes {
		t.Errorf("the replacement wrote the ACL %d more times; its entries were already the configured ones", f.ACLSets()-writes)
	}
}

// While inherit_parent is not set, a path that does not inherit, such as one an
// administrator locked down in DSM, is refused: the default would switch
// inheritance on without the plan showing it. One that inherits is written.
func TestACLCreateWithDefaultInheritance(t *testing.T) {
	t.Parallel()

	for name, inheritParent := range map[string]string{"left out": "", "null": "inherit_parent = null"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			f.SetACL("/media/films", false, nil)

			config := acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_acl" "test" {
  path    = "/media/films"
  entries = [%s]
  %s
}
`, aliceRead, inheritParent))

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{
						Config:      config,
						ExpectError: regexp.MustCompile(`(?s)Path inherits differently.*inherit_parent.*import[[:space:]]+block`),
					},
					{
						PreConfig: func() {
							if _, inherited := f.ACLExplicit("/media/films"); inherited || f.ACLSets() != 0 {
								t.Errorf("after the refused create, DSM inherits %t with %d ACL writes; want false and none", inherited, f.ACLSets())
							}

							f.SetACL("/media/films", true, nil)
						},
						Config: config,
						Check: resource.ComposeAggregateTestCheckFunc(
							dsmACL(f, true, "user:tfacc-alice:allow"),
							resource.TestCheckResourceAttr("synology_acl.test", "inherit_parent", "true"),
						),
					},
				},
			})
		})
	}
}

// An inherit_parent the configuration sets is written whatever DSM has, by the
// create and by an update that changes nothing else.
func TestACLWritesConfiguredInheritance(t *testing.T) {
	t.Parallel()

	for name, before := range map[string]bool{"switched on": false, "switched off": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			f.SetACL("/media/films", before, nil)

			step := func(inherit bool) resource.TestStep {
				return resource.TestStep{
					Config: aclConfig(f, inherit, aliceRead),
					Check: resource.ComposeAggregateTestCheckFunc(
						dsmACL(f, inherit, "user:tfacc-alice:allow"),
						resource.TestCheckResourceAttr("synology_acl.test", "inherit_parent", fmt.Sprint(inherit)),
					),
				}
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step(!before), step(before)},
			})

			if n := f.ACLSets(); n != 2 {
				t.Errorf("%d ACL writes, want 2 (the create and the update)", n)
			}
		})
	}
}

// An ACL imported while DSM lists its explicit entries in another order than
// the configuration plans nothing.
func TestACLImportInDSMOrderPlansNothing(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	team := entry("group", "tfacc-team", "deny", "delete", "delete_sub")
	team["inherit"] = map[string]any{"child_files": true, "child_folders": false, "this_folder": false, "all_descendants": false}

	everyone := entry("everyone", "Everyone", "allow", "read_data")

	// DSM's order: everyone first; the configuration lists the team first.
	f.SetACL("/media/films", true, []map[string]any{everyone, team})

	config := aclConfig(f, true, twoEntries)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       "synology_acl.test",
				ImportState:        true,
				ImportStateId:      "/media/films",
				ImportStatePersist: true,
			},
			{
				Config:   config,
				PlanOnly: true,
			},
		},
	})

	if f.ACLSets() != 0 {
		t.Errorf("%d ACL writes, want none", f.ACLSets())
	}
}

func TestACLRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ path, entries, want string }{
		{"media/films", aliceRead, `Invalid path`},
		{"/media/films", `{ principal_type = "user", type = "allow", permissions = ["read_data"] }`, `Missing principal`},
		{"/media/films", `{ principal_type = "owner", principal = "x", type = "allow", permissions = ["read_data"] }`, `Unexpected principal`},
		{"/media/films", `{ principal_type = "robot", principal = "x", type = "allow", permissions = ["read_data"] }`, `Invalid principal type`},
		{"/media/films", `{ principal_type = "user", principal = "tfacc-alice", type = "maybe", permissions = ["read_data"] }`, `Invalid type`},
		{"/media/films", `{ principal_type = "user", principal = "tfacc-alice", type = "allow", permissions = ["fly"] }`, `Invalid permissions`},
		{"/media/films", `{ principal_type = "user", principal = "tfacc-alice", type = "allow", permissions = [] }`, `Empty permissions`},
		{"/media/films", `{ principal_type = "user", principal = "tfacc-alice", type = "allow", permissions = ["read_data"], applies_to = ["x"] }`, `Invalid applies_to`},
		{"/media/films", `{ principal_type = "user", principal = "tfacc-alice", type = "allow", permissions = ["read_data"], applies_to = [] }`, `Empty applies_to`},
		{"/media/films", strings.Repeat(`{ principal_type = "everyone", type = "allow", permissions = ["read_data"] },`, 201), `Too many entries`},
	} {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_acl" "test" {
  path    = %q
  entries = [%s]
}
`, c.path, c.entries)),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(c.want),
				}},
			})
		})
	}
}

func TestACLApplyRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ path, entries, want string }{
		{"/media/none", aliceRead, `No such path`},
		{"/nothere/films", aliceRead, `No such shared folder`},
	} {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_acl" "test" {
  path    = %q
  entries = [%s]
}
`, c.path, c.entries)),
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if f.ACLSets() != 0 {
				t.Fatal("a refused ACL was written")
			}
		})
	}
}

// An entry naming a user DSM does not have fails the task that applies the ACL,
// which is the write's error, and nothing is stored.
func TestACLUnknownPrincipal(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      aclConfig(f, true, `{ principal_type = "user", principal = "tfacc-nobody", type = "allow", permissions = ["read_data"] }`),
			ExpectError: regexp.MustCompile(`(?s)Writing DSM ACL.*no[[:space:]]+such[[:space:]]+user[[:space:]]+or[[:space:]]+group`),
		}},
	})

	if entries, _ := f.ACLExplicit("/media/films"); len(entries) != 0 {
		t.Errorf("DSM holds %v, want no explicit entry", entries)
	}

	if f.ACLSets() != 1 || !f.ACLTasksStopped() {
		t.Errorf("%d ACL writes, tasks all stopped %t; want 1, its failed task ended", f.ACLSets(), f.ACLTasksStopped())
	}
}

// Entries that deny the account the provider signs in with are written like any
// others.
func TestACLDeniesSignInAccount(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		principal func(*dsmfake.Fake) string
		want      func(*dsmfake.Fake) string
	}{
		"as everyone": {
			func(*dsmfake.Fake) string { return `principal_type = "everyone"` },
			func(*dsmfake.Fake) string { return "everyone:Everyone:deny" },
		},
		"by name": {
			func(f *dsmfake.Fake) string {
				return fmt.Sprintf("principal_type = \"user\"\n      principal = %q", f.Username)
			},
			func(f *dsmfake.Fake) string { return "user:" + f.Username + ":deny" },
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			f.Users = append(f.Users, map[string]any{"name": f.Username, "uid": 1026})

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: aclConfig(f, true, fmt.Sprintf(`
    {
      %s
      type        = "deny"
      permissions = ["read_data", "write_data"]
    },
`, c.principal(f))),
					Check: resource.ComposeAggregateTestCheckFunc(
						dsmACL(f, true, c.want(f)),
						resource.TestCheckResourceAttr("synology_acl.test", "entries.0.type", "deny"),
					),
				}},
			})
		})
	}
}

// A path whose ACL DSM reports as not editable is refused before any write.
func TestACLNotEditable(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.LockACL("/media/films")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      aclConfig(f, true, aliceRead),
			ExpectError: regexp.MustCompile(`ACL cannot be changed`),
		}},
	})

	if n := f.ACLSets(); n != 0 {
		t.Errorf("%d ACL writes, want none", n)
	}
}

// An ACL whose path is deleted leaves state; one whose shared folder is
// missing stays.
func TestACLPathOrShareGone(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	config := aclConfig(f, true, aliceRead)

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
					f.RemovePath("/media/films")
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestACLDataSource(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	f.SetACL("/media/films", true, []map[string]any{{
		"owner_type": "user", "owner_name": "tfacc-alice", "owner_id": 1030, "permission_type": "deny",
		"permission": map[string]any{
			"read_data": false, "write_data": true, "exe_file": false, "append_data": false, "delete": false, "delete_sub": false,
			"read_attr": false, "write_attr": false, "read_ext_attr": false, "write_ext_attr": false, "read_perm": false,
			"change_perm": false, "take_ownership": false,
		},
		"inherit": map[string]any{"child_files": true, "child_folders": false, "this_folder": true, "all_descendants": false},
	}})

	ds := "data.synology_acl.films"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
data "synology_acl" "films" {
  path = "/media/films"
}

data "synology_acl" "root" {
  path = "/media"
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "real_path", "/volume1/media/films"),
				resource.TestCheckResourceAttr(ds, "inherit_parent", "true"),
				resource.TestCheckResourceAttr(ds, "acl_mode", "true"),
				resource.TestCheckResourceAttr(ds, "entries.#", "2"),
				resource.TestCheckResourceAttr(ds, "entries.0.principal", "tfacc-alice"),
				resource.TestCheckResourceAttr(ds, "entries.0.type", "deny"),
				resource.TestCheckResourceAttr(ds, "entries.0.level", "0"),
				resource.TestCheckResourceAttr(ds, "entries.0.no_propagate", "true"),
				resource.TestCheckResourceAttr(ds, "entries.0.permissions.#", "1"),
				resource.TestCheckResourceAttr(ds, "entries.0.applies_to.#", "2"),
				resource.TestCheckResourceAttr(ds, "entries.1.principal", "administrators"),
				resource.TestCheckResourceAttr(ds, "entries.1.level", "1"),
				resource.TestCheckResourceAttr("data.synology_acl.root", "inherit_parent", "false"),
				resource.TestCheckResourceAttr("data.synology_acl.root", "entries.#", "1"),
			),
		}},
	})
}

// Entries changed in DSM between the refresh and the apply are not
// overwritten.
func TestACLChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: aclConfig(f, true, aliceRead)},
			{
				PreConfig: func() {
					f.SetACLAfterGets(1, "/media/films", true, []map[string]any{entry("group", "tfacc-team", "allow", "read_data")})
				},
				Config:      aclConfig(f, false, twoEntries),
				ExpectError: regexp.MustCompile(`ACL changed after the plan`),
			},
		},
	})

	if n := f.ACLSets(); n != 1 {
		t.Errorf("set sent %d times, want 1 (the create)", n)
	}
}

// A set whose reply is lost but that took effect warns; one DSM acknowledges
// but never applies fails; a task that fails is the write's error. None is
// sent again.
func TestACLUncertainWrites(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		inject func(*dsmfake.Fake)
		want   string
	}{
		"lost reply":  {func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.ACL.set", 117) }, ``},
		"ignored":     {func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.ACL.set") }, `DSM accepted the change, but did not show it`},
		"task failed": {func(f *dsmfake.Fake) { f.FailNextACLTask(6213) }, `Writing DSM ACL(?s).*quota exceeded`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)
			step := resource.TestStep{PreConfig: func() { c.inject(f) }, Config: aclConfig(f, true, aliceRead)}

			if c.want != "" {
				step.ExpectError = regexp.MustCompile(c.want)
			} else {
				step.Check = dsmACL(f, true, "user:tfacc-alice:allow")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step},
			})

			if n := f.Calls("SYNO.Core.ACL.set"); n != 1 {
				t.Errorf("set sent %d times; a write is never sent again", n)
			}

			// A lost reply leaves no task id to end; DSM finishes the task
			// on its own.
			if name != "lost reply" && !f.ACLTasksStopped() {
				t.Error("a task was left running")
			}
		})
	}
}

// An update sends only the planned entries, so an explicit entry whose user or
// group was deleted leaves the ACL when the configuration does not hold it.
func TestACLUpdateDropsUnrecognisedPrincipal(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: aclConfig(f, true, aliceRead)},
			{
				PreConfig: func() {
					f.SetACL("/media/films", true, []map[string]any{entry("user", "tfacc-alice", "allow", "read_data", "exe_file", "read_attr", "read_ext_attr", "read_perm"), entry("user", "", "allow", "read_data")})
				},
				Config: aclConfig(f, false, twoEntries),
				Check:  dsmACL(f, false, "group:tfacc-team:deny", "everyone:Everyone:allow"),
			},
		},
	})

	if n := f.ACLSets(); n != 2 {
		t.Errorf("set sent %d times, want 2 (the create and the update)", n)
	}
}

// A shared folder recreated between the plan and the apply keeps its ACL: the
// update is refused, naming the path.
func TestACLShareReplacedAfterPlan(t *testing.T) {
	t.Parallel()

	f := newFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: aclConfig(f, true, aliceRead)},
			{
				Config: aclConfig(f, false, twoEntries),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.ReplaceShare("media") })},
				},
				ExpectError: regexp.MustCompile(`Shared folder is gone or was replaced(?s).*folder[[:space:]]+of[[:space:]]+"/media/films"`),
			},
		},
	})

	if n := f.ACLSets(); n != 1 {
		t.Errorf("set sent %d times, want 1 (the create)", n)
	}
}

// An ACL whose shared folder is recreated leaves state with a warning, and the
// next apply writes it to the new folder.
func TestACLRecreatedShare(t *testing.T) {
	t.Parallel()

	f := newFake(t)
	config := aclConfig(f, true, aliceRead)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.ReplaceShare("media")
					f.SetACL("/media/films", true, nil)
				},
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmACL(f, true, "user:tfacc-alice:allow"),
					resource.TestCheckResourceAttr("synology_acl.test", "share_uuid", "uuid-0001"),
				),
			},
		},
	})
}

// Entries, or values in them, that are unknown until apply skip the checks
// that need them; the plan goes through.
func TestACLValidationWithUnknownValues(t *testing.T) {
	t.Parallel()

	for name, entries := range map[string]string{
		"unknown permission": `[for p in [terraform_data.x.output] : { principal_type = "everyone", type = "allow", permissions = [p] }]`,
		"unknown principal":  `[{ principal_type = "everyone", principal = terraform_data.x.output, type = "allow", permissions = ["read_data"] }]`,
		"unknown list":       `[for i in range(length(terraform_data.x.output)) : { principal_type = "everyone", type = "allow", permissions = ["read_data"] }]`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := newFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "x" {
  input = "read_data"
}

resource "synology_acl" "test" {
  path    = "/media/films"
  entries = %s
}
`, entries)),
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				}},
			})
		})
	}
}
