package filestation_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func linkConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_sharing_link\" \"test\" {\n  path = \"/tfacc-s/docs\"\n"+body+"\n}\n")
}

// linkPassword checks the password DSM stores for the only link.
func linkPassword(f *dsmfake.Fake, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ids := f.LinkIDs()
		if len(ids) != 1 || !f.LinkPassword(ids[0], want) {
			return fmt.Errorf("links %d; the only link's password is not the one configured", len(ids))
		}

		return nil
	}
}

func TestFileStationSharingLink(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")
	name := "synology_filestation_sharing_link.test"

	var id string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if n := f.LinkCount(); n != 0 {
				return fmt.Errorf("%d links remain", n)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: linkConfig(f, `
  password_wo         = "one"
  password_wo_version = 1
  expires_at          = "2031-01-02 03:04:05"
  access_limit        = 5
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					linkPassword(f, "one"),
					resource.TestCheckResourceAttr(name, "status", "valid"),
					resource.TestCheckResourceAttr(name, "is_folder", "true"),
					resource.TestCheckResourceAttr(name, "public", "false"),
					resource.TestCheckNoResourceAttr(name, "password_wo"),
					func(s *terraform.State) error {
						rs := s.RootModule().Resources[name].Primary
						id = rs.Attributes["id"]

						if id == "" || !strings.HasSuffix(rs.Attributes["url"], "/sharing/"+id) {
							return fmt.Errorf("the link's url does not end in its id")
						}

						return nil
					},
				),
			},
			{
				// A new password version sends the password again.
				Config: linkConfig(f, `
  password_wo         = "two"
  password_wo_version = 2
  expires_at          = "2031-01-02 03:04:05"
`),
				Check: resource.ComposeAggregateTestCheckFunc(linkPassword(f, "two"), resource.TestCheckNoResourceAttr(name, "access_limit")),
			},
			{
				Config: linkConfig(f, `  allowed_groups = ["administrators"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "allowed_groups.#", "1"),
					resource.TestCheckNoResourceAttr(name, "expires_at"),
				),
			},
			{
				// Back to a password: it is sent again, so DSM's old one does
				// not come back.
				Config: linkConfig(f, "  password_wo = \"three\"\n  password_wo_version = 2"),
				Check:  linkPassword(f, "three"),
			},
			{
				// Protection changed in DSM shows as a diff.
				PreConfig:          func() { f.SetLinkProtection(f.LinkIDs()[0], "none") },
				Config:             linkConfig(f, "  password_wo = \"three\"\n  password_wo_version = 2"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: linkConfig(f, "  password_wo = \"three\"\n  password_wo_version = 2"),
				Check: resource.ComposeAggregateTestCheckFunc(linkPassword(f, "three"), func(*terraform.State) error {
					if f.LinkIDs()[0] != id {
						return fmt.Errorf("the link was replaced, not updated")
					}

					return nil
				}),
			},
			{
				// Imported by path; the password version stays unknown to DSM.
				Config:                  linkConfig(f, "  password_wo = \"three\"\n  password_wo_version = 2"),
				ResourceName:            name,
				ImportState:             true,
				ImportStateId:           "/tfacc-s/docs",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{
				Config:          linkConfig(f, "  password_wo = \"three\"\n  password_wo_version = 2"),
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				ExpectNonEmptyPlan: true,
			},
			{
				// A public link, deliberately.
				Config: linkConfig(f, "  public = true"),
				Check:  resource.TestCheckResourceAttr(name, "public", "true"),
			},
			{
				// Deleted in DSM: the next apply makes a new one.
				PreConfig: func() { f.RemoveLink(f.LinkIDs()[0]) },
				Config:    linkConfig(f, "  public = true"),
				Check: func(*terraform.State) error {
					if ids := f.LinkIDs(); len(ids) != 1 || ids[0] == id {
						return fmt.Errorf("links %v after the re-create", ids)
					}

					return nil
				},
			},
		},
	})
}

func TestFileStationSharingLinkRefusals(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")

	for want, body := range map[string]string{
		`Missing protection`:          ``,
		`Conflicting protection`:      "  public = true\n  allowed_users = [\"a\"]",
		`Missing password_wo_version`: `  password_wo = "x"`,
		`Invalid date`:                "  public = true\n  expires_at = \"2031-01-02\"",
		`Invalid access limit`:        "  public = true\n  access_limit = 0",
		`Empty list`:                  `  allowed_users = []`,
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: linkConfig(f, body), PlanOnly: true, ExpectError: regexp.MustCompile(want)}},
			})
		})
	}
}

// A path that already has a link is refused, never adopted; a create whose
// reply was lost finds its one new link.
func TestFileStationSharingLinkCreate(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")
	config := linkConfig(f, "  public = true")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.FileStation.Sharing.create", 100) },
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)reply was lost`),
			},
			{
				// Tainted: replaced by a new link.
				Config: config,
				Check: func(*terraform.State) error {
					if n := f.LinkCount(); n != 1 {
						return fmt.Errorf("%d links, want 1", n)
					}

					return nil
				},
			},
		},
	})

	g := fileStationFake(t)
	g.AddFolder("/tfacc-s/docs")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(g),
		Steps: []resource.TestStep{
			{Config: linkConfig(g, "  public = true")},
			{
				Config: linkConfig(g, "  public = true") + `
resource "synology_filestation_sharing_link" "second" {
  path   = "/tfacc-s/docs"
  public = true
}
`,
				ExpectError: regexp.MustCompile(`Path is already shared`),
			},
		},
	})
}

// A password rotation whose edit DSM refused, or whose reply was lost, keeps
// the prior password_wo_version: DSM shows no password, so the read-back
// cannot tell whether the new one took, and the next apply sends it again.
func TestFileStationSharingLinkPasswordRotationNotConfirmed(t *testing.T) {
	t.Parallel()

	for label, fail := range map[string]func(*dsmfake.Fake){
		"refused":              func(f *dsmfake.Fake) { f.FailOnce("SYNO.FileStation.Sharing.edit", 407) },
		"reply lost, not made": func(f *dsmfake.Fake) { f.FailOnce("SYNO.FileStation.Sharing.edit", 100) },
		"reply lost, made":     func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.FileStation.Sharing.edit", 100) },
	} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/docs")
			name := "synology_filestation_sharing_link.test"
			two := linkConfig(f, "  password_wo = \"two\"\n  password_wo_version = 2")

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: linkConfig(f, "  password_wo = \"one\"\n  password_wo_version = 1")},
					{
						PreConfig:   func() { fail(f) },
						Config:      two,
						ExpectError: regexp.MustCompile(`The password may not have changed`),
					},
					{
						// State kept version 1: the plan sends the password again.
						Config: two, PlanOnly: true, ExpectNonEmptyPlan: true,
					},
					{
						Config: two,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(name, "password_wo_version", "2"),
							linkPassword(f, "two"),
						),
					},
				},
			})
		})
	}
}

// A link that becomes password-protected carries the password with the edit:
// a refused edit keeps the prior state, so the next apply sends it again.
func TestFileStationSharingLinkToPasswordNotConfirmed(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")
	name := "synology_filestation_sharing_link.test"
	password := linkConfig(f, "  password_wo = \"one\"\n  password_wo_version = 1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: linkConfig(f, "  public = true")},
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.FileStation.Sharing.edit", 100) },
				Config:      password,
				ExpectError: regexp.MustCompile(`The password may not have changed`),
			},
			{Config: password, PlanOnly: true, ExpectNonEmptyPlan: true},
			{
				Config: password,
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(name, "password_wo_version", "1"), linkPassword(f, "one")),
			},
		},
	})
}

// Two link resources on one path, created in the same apply: Terraform may
// run both creates at once, and the fake holds the first one's list until the
// other has had its chance to create. Exactly one link is made; the other
// resource is refused.
func TestFileStationSharingLinkParallelCreateSamePath(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")

	created := make(chan struct{})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.AfterOnce("SYNO.FileStation.Sharing.list", func() {
						f.AfterOnce("SYNO.FileStation.Sharing.create", func() { close(created) })

						select {
						case <-created:
						case <-time.After(2 * time.Second):
						}
					})
				},
				Config: linkConfig(f, "  public = true") + `
resource "synology_filestation_sharing_link" "second" {
  path   = "/tfacc-s/docs"
  public = true
}
`,
				ExpectError: regexp.MustCompile(`Path is already shared`),
			},
			{
				// One link was made, by whichever create ran first. This step
				// only destroys it: keeping test would, when second won,
				// destroy second's link and create test's in one apply, in
				// either order.
				PreConfig: func() {
					if n := f.LinkCount(); n != 1 {
						t.Errorf("the apply left %d links to /tfacc-s/docs", n)
					}
				},
				Config: acctest.FakeConfig(f, ""),
				Check: func(*terraform.State) error {
					if n := f.LinkCount(); n != 0 {
						return fmt.Errorf("destroy left %d links to /tfacc-s/docs", n)
					}

					return nil
				},
			},
		},
	})
}

// DSM ignores an empty account list in an edit, so an account-protected link
// that drops every group (or user) cannot be edited to that: the plan makes a
// new link, which holds the users alone.
func TestFileStationSharingLinkDropGroups(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")
	name := "synology_filestation_sharing_link.test"

	var first string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: linkConfig(f, "  allowed_users = [\"admin\"]\n  allowed_groups = [\"administrators\"]"),
				Check:  func(*terraform.State) error { first = f.LinkIDs()[0]; return nil },
			},
			{
				// Users alone: the groups DSM would keep make a new link.
				Config: linkConfig(f, "  allowed_users = [\"admin\"]"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate)},
				},
				Check: func(*terraform.State) error {
					ids := f.LinkIDs()
					if len(ids) != 1 || ids[0] == first {
						return fmt.Errorf("links %d; the link was not replaced", len(ids))
					}

					if users, groups := f.LinkAccounts(ids[0]); len(users) != 1 || len(groups) != 0 {
						return fmt.Errorf("the new link lists %d users and %d groups", len(users), len(groups))
					}

					return nil
				},
			},
			{Config: linkConfig(f, "  allowed_users = [\"admin\"]"), PlanOnly: true},
			{
				// Password, then users alone again: DSM kept the old groups
				// through the password protection, so this makes a new link
				// too.
				PreConfig: func() {
					ids := f.LinkIDs()
					f.SetLinkGroups(ids[0], []string{"administrators"})
				},
				Config: linkConfig(f, "  password_wo = \"one\"\n  password_wo_version = 1"),
			},
			{
				Config: linkConfig(f, "  allowed_users = [\"admin\"]"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
	})
}
