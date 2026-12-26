package container_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	regAddr = "synology_container_registry.test"
	regName = "tfacc-reg"
)

func registryConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_container_registry\" \"test\" {\n  name = \""+regName+"\"\n"+body+"\n}\n")
}

func registryHas(f *dsmfake.Fake, url, username string, trust bool, password string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		r, ok := f.DockerRegistry(regName)
		if !ok {
			return fmt.Errorf("no registry %s", regName)
		}

		if r.URL != url || r.Username != username || r.TrustSelfSigned != trust {
			return fmt.Errorf("registry = %+v, want url %s, username %s, trust %v", r, url, username, trust)
		}

		if !f.RegistryPassword(regName, password) {
			return fmt.Errorf("registry %s does not hold the expected password", regName)
		}

		return nil
	}
}

func registryGone(f *dsmfake.Fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, ok := f.DockerRegistry(regName); ok {
			return fmt.Errorf("registry %s still exists", regName)
		}

		return nil
	}
}

func sentKeys(f *dsmfake.Fake, apiMethod string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.LastKeys(apiMethod)
		for _, k := range want {
			if !slices.Contains(got, k) {
				return fmt.Errorf("%s sent %v, want %s among them", apiMethod, got, k)
			}
		}

		return nil
	}
}

func TestContainerRegistryLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             registryGone(f),
		Steps: []resource.TestStep{
			{
				Config: registryConfig(f, `
  url                 = "https://registry.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-one"
  password_wo_version = 1
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(regAddr, "url", "https://registry.example.com"),
					resource.TestCheckResourceAttr(regAddr, "username", "tfacc-user"),
					resource.TestCheckResourceAttr(regAddr, "trust_self_signed", "false"),
					resource.TestCheckResourceAttr(regAddr, "password_wo_version", "1"),
					resource.TestCheckNoResourceAttr(regAddr, "password_wo"),
					registryHas(f, "https://registry.example.com", "tfacc-user", false, "secret-one"),
					sentKeys(f, "SYNO.Docker.Registry.create", "enable_registry_mirror", "mirror_urls", "password"),
				),
			},
			{
				ResourceName: regAddr, ImportState: true, ImportStateId: regName, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "name", ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{
				// Imported without a password, the configuration has none.
				Config:       registryConfig(f, "  url = \"https://registry.example.com\"\n  username = \"tfacc-user\""),
				ResourceName: regAddr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				// Without a new version the stored password stays.
				Config: registryConfig(f, `
  url                 = "https://registry2.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-two"
  password_wo_version = 1
  trust_self_signed   = true
`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(regAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					registryHas(f, "https://registry2.example.com", "tfacc-user", true, "secret-one"),
					sentKeys(f, "SYNO.Docker.Registry.set", "oldname", "handle_mirror", "password"),
				),
			},
			{
				// A new version sends the password.
				Config: registryConfig(f, `
  url                 = "https://registry2.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-two"
  password_wo_version = 2
  trust_self_signed   = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					registryHas(f, "https://registry2.example.com", "tfacc-user", true, "secret-two"),
					resource.TestCheckResourceAttr(regAddr, "password_wo_version", "2"),
				),
			},
			{
				// A change made in DSM shows as a diff and is reverted.
				PreConfig: func() { f.SetDockerRegistry(regName, "https://other.example.com") },
				Config: registryConfig(f, `
  url                 = "https://registry2.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-two"
  password_wo_version = 2
  trust_self_signed   = true
`),
				Check: registryHas(f, "https://registry2.example.com", "tfacc-user", true, "secret-two"),
			},
			{
				// A new user name alone keeps the stored password.
				Config: registryConfig(f, `
  url                 = "https://registry2.example.com"
  username            = "tfacc-other"
  password_wo         = "secret-three"
  password_wo_version = 2
  trust_self_signed   = true
`),
				Check: registryHas(f, "https://registry2.example.com", "tfacc-other", true, "secret-two"),
			},
		},
	})
}

func TestContainerRegistryRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerRegistry(regName, "https://registry.example.com", "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             registryGone(f),
		Steps: []resource.TestStep{
			{
				Config:      registryConfig(f, `  url = "https://registry.example.com"`),
				ExpectError: regexp.MustCompile(`(?s)already has a registry entry named "tfacc-reg".*import`),
			},
			{
				// Created by someone else between the read and the create.
				PreConfig: func() {
					f.RemoveDockerRegistry(regName)
					f.BeforeDockerCall("SYNO.Docker.Registry.create", func() {
						f.AddDockerRegistry(regName, "https://registry.example.com", "")
					})
				},
				Config:      registryConfig(f, `  url = "https://registry.example.com"`),
				ExpectError: regexp.MustCompile(`appeared\s+in\s+DSM\s+while\s+this\s+one\s+was\s+being\s+created`),
			},
			{
				// Refused for another reason.
				PreConfig: func() {
					f.RemoveDockerRegistry(regName)
					f.FailOnce("SYNO.Docker.Registry.create", 1051)
				},
				Config:      registryConfig(f, `  url = "https://registry.example.com"`),
				ExpectError: regexp.MustCompile(`DSM error 1051`),
			},
			{Config: registryConfig(f, `  url = "https://registry.example.com"`)},
			{
				// Deleted outside Terraform: created again.
				PreConfig: func() { f.RemoveDockerRegistry(regName) },
				Config:    registryConfig(f, `  url = "https://registry.example.com"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(regAddr, plancheck.ResourceActionCreate),
				}},
			},
			{
				// Deleted between the plan and the apply.
				Config: registryConfig(f, `  url = "https://registry2.example.com"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.RemoveDockerRegistry(regName) }),
				}},
				ExpectError: regexp.MustCompile(`Container registry is missing on DSM`),
			},
		},
	})
}

// registryVersionNull checks that the prior state holds the entry without a
// password version.
type registryVersionNull struct{}

func (registryVersionNull) CheckPlan(_ context.Context, req plancheck.CheckPlanRequest, resp *plancheck.CheckPlanResponse) {
	if req.Plan.PriorState == nil || req.Plan.PriorState.Values == nil || req.Plan.PriorState.Values.RootModule == nil {
		resp.Error = fmt.Errorf("the plan has no prior state")
		return
	}

	for _, r := range req.Plan.PriorState.Values.RootModule.Resources {
		if r.Address == regAddr {
			if v := r.AttributeValues["password_wo_version"]; v != nil {
				resp.Error = fmt.Errorf("password_wo_version is %v in state, want null", v)
			}

			return
		}
	}

	resp.Error = fmt.Errorf("%s is not in state", regAddr)
}

// A create whose reply was lost saves the entry as tainted and without a
// password version: once untainted, it gets its password again.
func TestContainerRegistryLostCreate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := registryConfig(f, `
  url                 = "https://registry.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-one"
  password_wo_version = 1
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             registryGone(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Docker.Registry.create", 117) },
				Config:      config,
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPreRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(regAddr, plancheck.ResourceActionDestroyBeforeCreate),
					registryVersionNull{},
				}},
			},
		},
	})
}

// The provider writes every entry with mirrors off, which would change an
// entry DSM ships, so it refuses to update one.
func TestContainerRegistryKeepsBuiltinEntry(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
import {
  to = synology_container_registry.test
  id = "Docker Hub"
}

resource "synology_container_registry" "test" {
  name = "Docker Hub"
  url  = "https://registry.example.com"
}
`),
				ExpectError: regexp.MustCompile(`Built-in registry entry`),
			},
			{
				// Forget it, so the test's destroy leaves it.
				Config: acctest.FakeConfig(f, `
removed {
  from = synology_container_registry.test
  lifecycle {
    destroy = false
  }
}
`),
			},
		},
	})

	if n := f.Calls("SYNO.Docker.Registry.set"); n != 0 {
		t.Fatalf("set sent %d times", n)
	}
}

func TestContainerRegistryLostPassword(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(version int) string {
		return registryConfig(f, fmt.Sprintf(`
  url                 = "https://registry.example.com"
  username            = "tfacc-user"
  password_wo         = "secret-%d"
  password_wo_version = %d
`, version, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(1)},
			{
				// The reply to the set that carried the password is lost: the
				// old version stays, so the next apply sends it again.
				PreConfig:   func() { f.FailAfterOnce("SYNO.Docker.Registry.set", 117) },
				Config:      config(2),
				ExpectError: regexp.MustCompile(`The password may not have changed`),
			},
			{
				Config:             config(2),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config(2), Check: registryHas(f, "https://registry.example.com", "tfacc-user", false, "secret-2")},
		},
	})
}

func TestContainerRegistryValidation(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, tc := range []struct{ body, want string }{
		{`  url = "ftp://registry.example.com"`, `must start with https:// or http://`},
		{"  url = \"https://registry.example.com\"\n  password_wo = \"x\"", `Missing password_wo_version`},
		{"  url = \"https://registry.example.com\"\n  password_wo_version = 1", `password_wo_version without password_wo`},
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps:                    []resource.TestStep{{Config: registryConfig(f, tc.body), PlanOnly: true, ExpectError: regexp.MustCompile(tc.want)}},
		})
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f,
				"resource \"synology_container_registry\" \"test\" {\n  name = \"\"\n  url  = \"https://registry.example.com\"\n}\n"),
			PlanOnly:    true,
			ExpectError: regexp.MustCompile(`Invalid registry name`),
		}},
	})
}

// DSM keeps a space at the end of an entry's name.
func TestContainerRegistryNameTrailingSpace(t *testing.T) {
	t.Parallel()

	const name = regName + " "

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if _, ok := f.DockerRegistry(name); ok {
				return fmt.Errorf("registry %q still exists", name)
			}

			return nil
		},
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_container_registry" "test" {
  name = %q
  url  = "https://registry.example.com"
}
`, name)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(regAddr, "name", name),
				func(*terraform.State) error {
					if _, ok := f.DockerRegistry(name); !ok {
						return fmt.Errorf("no registry %q", name)
					}

					return nil
				},
			),
		}},
	})
}

func TestContainerRegistriesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerRegistry("tfacc-a", "https://registry.example.com", "tfacc-user")

	const ds = "data.synology_container_registries.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_container_registries" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "active", "Docker Hub"),
				resource.TestCheckResourceAttr(ds, "registries.#", "2"),
				resource.TestCheckResourceAttr(ds, "registries.0.name", "Docker Hub"),
				resource.TestCheckResourceAttr(ds, "registries.0.builtin", "true"),
				resource.TestCheckResourceAttr(ds, "registries.0.active", "true"),
				resource.TestCheckNoResourceAttr(ds, "registries.0.username"),
				resource.TestCheckResourceAttr(ds, "registries.1.name", "tfacc-a"),
				resource.TestCheckResourceAttr(ds, "registries.1.username", "tfacc-user"),
				resource.TestCheckResourceAttr(ds, "registries.1.active", "false"),
				resource.TestCheckResourceAttr(ds, "registries.1.trust_self_signed", "false"),
			),
		}},
	})
}

func TestContainerRegistryNotShown(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Registry.create") },
				Config:      registryConfig(f, `  url = "https://registry.example.com"`),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{Config: registryConfig(f, `  url = "https://registry.example.com"`)},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Registry.set") },
				Config:      registryConfig(f, `  url = "https://registry2.example.com"`),
				ExpectError: regexp.MustCompile(`reads back differently from the configuration`),
			},
			{Config: registryConfig(f, `  url = "https://registry2.example.com"`), Check: registryHas(f, "https://registry2.example.com", "", false, "")},
		},
	})
}

// Registry writes run one at a time, each with the read before it and the
// read-back: with five entries created, changed and deleted in one apply
// each, no registry request reaches DSM while a write is under way.
func TestContainerRegistryWritesOneAtATime(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetRegistryWriteHold(100 * time.Millisecond)

	config := func(host string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_container_registry" "test" {
  count = 5
  name  = "tfacc-reg-${count.index}"
  url   = "https://%s-${count.index}.example.com"
}
`, host))
	}

	none := func(*terraform.State) error {
		if n := f.RegistryOverlaps(); n != 0 {
			return fmt.Errorf("%d registry requests reached DSM while a registry write was under way", n)
		}

		return nil
	}

	entries := func(host string) resource.TestCheckFunc {
		return func(*terraform.State) error {
			for i := range 5 {
				name := fmt.Sprintf("tfacc-reg-%d", i)
				if r, ok := f.DockerRegistry(name); !ok || r.URL != fmt.Sprintf("https://%s-%d.example.com", host, i) {
					return fmt.Errorf("registry %s = %+v, %v", name, r, ok)
				}
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(s *terraform.State) error {
			for i := range 5 {
				if _, ok := f.DockerRegistry(fmt.Sprintf("tfacc-reg-%d", i)); ok {
					return fmt.Errorf("registry tfacc-reg-%d still exists", i)
				}
			}

			return none(s)
		},
		Steps: []resource.TestStep{
			{
				Config: config("registry"),
				Check:  resource.ComposeAggregateTestCheckFunc(entries("registry"), none, dockerCalls(f, "SYNO.Docker.Registry.create", 5)),
			},
			{
				Config: config("mirror"),
				Check:  resource.ComposeAggregateTestCheckFunc(entries("mirror"), none, dockerCalls(f, "SYNO.Docker.Registry.set", 5)),
			},
		},
	})
}
