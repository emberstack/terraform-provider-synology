package delegation_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func rolesFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Users = append(f.Users,
		map[string]any{"name": "tfacc-u", "uid": 1100, "description": "", "email": "", "expired": "normal"},
		map[string]any{"name": f.Username, "uid": 1026, "description": "", "email": "", "expired": "normal"})
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-g", "gid": 65600, "description": ""})

	return f
}

func rolesConfig(f *dsmfake.Fake, typ, name string, roles ...string) string {
	quoted := make([]string, len(roles))
	for i, r := range roles {
		quoted[i] = fmt.Sprintf("%q", r)
	}

	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_delegated_roles" "test" {
  principal_type = %q
  name           = %q
  roles          = [%s]
}
`, typ, name, strings.Join(quoted, ", ")))
}

func dsmRoles(f *dsmfake.Fake, typ, name, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Roles(typ, name); got != want {
			return fmt.Errorf("DSM roles of %s %s = %q, want %q", typ, name, got, want)
		}

		return nil
	}
}

func TestDelegatedRolesLifecycle(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// Destroy removes every role.
		CheckDestroy: dsmRoles(f, "user", "tfacc-u", ""),
		Steps: []resource.TestStep{
			{
				Config: rolesConfig(f, "user", "tfacc-u", "system_monitoring"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_delegated_roles.test", "id", "user:tfacc-u"),
					resource.TestCheckResourceAttr("synology_delegated_roles.test", "roles.#", "1"),
					dsmRoles(f, "user", "tfacc-u", "system_monitoring"),
				),
			},
			{
				Config: rolesConfig(f, "user", "tfacc-u", "service", "shared_folder"),
				Check:  dsmRoles(f, "user", "tfacc-u", "service,shared_folder"),
			},
			{
				ResourceName:      "synology_delegated_roles.test",
				ImportState:       true,
				ImportStateId:     "user:tfacc-u",
				ImportStateVerify: true,
			},
			{
				ResourceName:    "synology_delegated_roles.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Drift made in DSM shows and is put back.
				PreConfig: func() { f.SetRoles("user", "tfacc-u", "login") },
				Config:    rolesConfig(f, "user", "tfacc-u", "service", "shared_folder"),
				Check:     dsmRoles(f, "user", "tfacc-u", "service,shared_folder"),
			},
		},
	})
}

func TestDelegatedRolesGroup(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             dsmRoles(f, "group", "tfacc-g", ""),
		Steps: []resource.TestStep{
			{
				Config: rolesConfig(f, "group", "tfacc-g", "shared_folder"),
				Check:  dsmRoles(f, "group", "tfacc-g", "shared_folder"),
			},
			{
				Config: rolesConfig(f, "group", "tfacc-g"),
				Check:  dsmRoles(f, "group", "tfacc-g", ""),
			},
		},
	})
}

func TestDelegatedRolesCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)
	f.SetRoles("user", "tfacc-u", "login")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      rolesConfig(f, "user", "tfacc-u", "login"),
			ExpectError: regexp.MustCompile(`(?s)already holds login.*import`),
		}},
	})

	if f.Calls("SYNO.Core.ActionPriv.set") != 0 {
		t.Fatal("a set was sent for a principal that holds roles")
	}
}

func TestDelegatedRolesRefusals(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)
	f.Users = append(f.Users, map[string]any{"name": "tfacc-admin", "uid": 1101, "description": "", "email": "", "expired": "normal"})
	f.SetMembers("administrators", "admin", f.Username, "tfacc-admin")

	cases := []struct {
		config string
		want   string
	}{
		{rolesConfig(f, "user", "tfacc-u", "bogus_role"), `Unknown role`},
		{rolesConfig(f, "users", "tfacc-u", "service"), `Invalid principal_type`},
		{rolesConfig(f, "group", "administrators", "service"), `already holds every administrative right`},
		{rolesConfig(f, "user", "admin", "service"), `built-in DSM account`},
		{rolesConfig(f, "user", "GUEST", "service"), `built-in DSM account`},
		{rolesConfig(f, "user", f.Username, "service"), `the account the provider signs in with`},
		{rolesConfig(f, "user", "tfacc-admin", "service"), `member of administrators`},
		{rolesConfig(f, "user", "tfacc-nobody", "service"), `No such user`},
	}

	steps := make([]resource.TestStep, 0, len(cases))
	for _, tc := range cases {
		steps = append(steps, resource.TestStep{Config: tc.config, ExpectError: regexp.MustCompile(tc.want)})
	}

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: steps})

	if f.Calls("SYNO.Core.ActionPriv.set") != 0 {
		t.Fatal("a set was sent for a refused principal")
	}
}

// A principal deleted outside Terraform takes its roles along; the resource
// leaves state and the next apply fails on the missing principal.
func TestDelegatedRolesPrincipalDeleted(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rolesConfig(f, "user", "tfacc-u", "service")},
			{
				PreConfig:          func() { f.RemoveUser("tfacc-u") },
				Config:             rolesConfig(f, "user", "tfacc-u", "service"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: acctest.FakeConfig(f, ``),
			},
		},
	})
}

func TestDelegatedRolesInvalidImportID(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        rolesConfig(f, "user", "tfacc-u", "service"),
			ResourceName:  "synology_delegated_roles.test",
			ImportState:   true,
			ImportStateId: "tfacc-u",
			ExpectError:   regexp.MustCompile(`Invalid import ID`),
		}},
	})
}

// A change made in DSM between the plan and the apply stops the apply.
func TestDelegatedRolesChangedAfterPlan(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: rolesConfig(f, "user", "tfacc-u", "service")},
			{
				PreConfig:   func() { f.SetRolesOnRead(2, "user", "tfacc-u", "service", "login") },
				Config:      rolesConfig(f, "user", "tfacc-u", "service", "shared_folder"),
				ExpectError: regexp.MustCompile(`Roles changed after the plan`),
			},
			{
				Config: rolesConfig(f, "user", "tfacc-u", "service", "shared_folder"),
				Check:  dsmRoles(f, "user", "tfacc-u", "service,shared_folder"),
			},
		},
	})
}

// A set whose reply is lost is read back, never sent again.
func TestDelegatedRolesLostReply(t *testing.T) {
	t.Parallel()

	f := rolesFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig: func() { f.FailAfterOnce("SYNO.Core.ActionPriv.set", 100) },
			Config:    rolesConfig(f, "user", "tfacc-u", "service"),
			Check: resource.ComposeAggregateTestCheckFunc(
				dsmRoles(f, "user", "tfacc-u", "service"),
				func(*terraform.State) error {
					if got := f.Calls("SYNO.Core.ActionPriv.set"); got != 1 {
						return fmt.Errorf("%d set calls, want 1", got)
					}
					return nil
				},
			),
		}},
	})
}
