package task_test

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

func triggeredBody(name, owner, event, script, more string) string {
	return fmt.Sprintf(`  name    = %q
  owner   = %q
  event   = %q
  enabled = false
  script  = %q
%s`, name, owner, event, script, more)
}

func triggeredIs(f *dsmfake.Fake, name string, want map[string]any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got := f.TriggeredTask(name)
		if got == nil {
			return fmt.Errorf("no triggered task %s", name)
		}

		for k, v := range want {
			if fmt.Sprint(got[k]) != fmt.Sprint(v) {
				return fmt.Errorf("triggered task %s = %v, want %v (%v)", k, got[k], v, got)
			}
		}

		return nil
	}
}

func TestTaskTriggeredScriptLifecycle(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	owner := f.Username

	two := func(more string) string {
		return acctest.FakeConfig(f, `
resource "synology_task_triggered_script" "first" {
`+triggeredBody("tfacc-ea", owner, "bootup", "true", "")+`
}

resource "synology_task_triggered_script" "test" {
`+triggeredBody("tfacc-eb", owner, "bootup", "true", `  depends_on_tasks = [synology_task_triggered_script.first.name]
`+more)+`
}
`)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: resource.ComposeAggregateTestCheckFunc(
			triggeredGone(f, "tfacc-ea"),
			triggeredGone(f, "tfacc-eb"),
		),
		Steps: []resource.TestStep{
			{
				Config: two(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(triggeredAddr, "id", "tfacc-eb"),
					resource.TestCheckResourceAttr(triggeredAddr, "depends_on_tasks.0", "tfacc-ea"),
					resource.TestCheckResourceAttr(triggeredAddr, "enabled", "false"),
					triggeredIs(f, "tfacc-eb", map[string]any{"depend_on_task": "[tfacc-ea]", "owner": map[string]string{"1026": owner}, "event": "bootup"}),
				),
			},
			{
				ResourceName:      triggeredAddr,
				ImportState:       true,
				ImportStateId:     "tfacc-eb",
				ImportStateVerify: true,
			},
			{
				ResourceName:    triggeredAddr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: two(`  notification = {
    emails = ["a@example.com"]
  }
`),
				Check: triggeredIs(f, "tfacc-eb", map[string]any{"notify_enable": true, "notify_mail": "a@example.com", "notify_if_error": false}),
			},
			{
				// The script changed in DSM shows as a diff.
				PreConfig:          func() { f.SetTriggeredScript("tfacc-eb", "echo edited") },
				Config:             two(""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: two(`  script_wo         = "echo secret"
  script_wo_version = 1
`),
				ExpectError: regexp.MustCompile(`Conflicting script`),
			},
			{
				// Deleted in DSM: planned again.
				PreConfig:          func() { f.RemoveTriggeredTask("tfacc-eb") },
				Config:             two(""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: two("")},
		},
	})
}

func TestTaskTriggeredScriptWriteOnlyAndEvent(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	owner := f.Username

	wo := func(event, script string, version int) string {
		return triggeredConfig(f, fmt.Sprintf(`  name              = "tfacc-wo"
  owner             = %q
  event             = %q
  enabled           = false
  script_wo         = %q
  script_wo_version = %d
`, owner, event, script, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             triggeredGone(f, "tfacc-wo"),
		Steps: []resource.TestStep{
			{
				Config: wo("shutdown", "echo one", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(triggeredAddr, "script"),
					triggeredIs(f, "tfacc-wo", map[string]any{"operation": "echo one", "event": "shutdown"}),
				),
			},
			{
				Config: wo("shutdown", "echo two", 1),
				Check:  triggeredIs(f, "tfacc-wo", map[string]any{"operation": "echo one"}),
			},
			{
				Config: wo("shutdown", "echo two", 2),
				Check:  triggeredIs(f, "tfacc-wo", map[string]any{"operation": "echo two"}),
			},
			{
				// The event changes in place.
				Config: wo("bootup", "echo two", 2),
				Check:  triggeredIs(f, "tfacc-wo", map[string]any{"operation": "echo two", "event": "bootup"}),
			},
		},
	})

	if n := f.Calls("SYNO.Core.EventScheduler.delete"); n != 1 {
		t.Fatalf("delete sent %d times, want 1 (the destroy)", n)
	}
}

func TestTaskTriggeredScriptCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	f.AddTriggeredTask("tfacc-taken", f.Username, "1026", "echo theirs")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      triggeredConfig(f, triggeredBody("tfacc-taken", f.Username, "bootup", "true", "")),
			ExpectError: regexp.MustCompile(`(?s)already\s+has\s+a\s+triggered\s+task.*import`),
		}},
	})

	if f.Calls("SYNO.Core.EventScheduler.create") != 0 {
		t.Fatal("a create was sent for a name a task has")
	}
}

// A create whose reply was lost is saved as tainted only when DSM holds
// exactly what was sent; 117, DSM's answer for a taken name, is also its
// answer for a busy system.
func TestTaskTriggeredScriptLostReply(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             triggeredGone(f, "tfacc-lost"),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Core.EventScheduler.create", 117) },
				Config:      triggeredConfig(f, triggeredBody("tfacc-lost", f.Username, "bootup", "true", "")),
				ExpectError: regexp.MustCompile(`DSM triggered task created, but the reply was lost`),
			},
		},
	})

	if n := f.Calls("SYNO.Core.EventScheduler.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}

	g := taskFake(t)
	defer func() {
		if n := g.Calls("SYNO.Core.EventScheduler.create"); n != 1 {
			t.Errorf("create sent %d times, want 1", n)
		}
	}()

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(g),
		Steps: []resource.TestStep{
			{
				// DSM did nothing: nothing is saved, and the create is not
				// sent again.
				PreConfig:   func() { g.FailOnce("SYNO.Core.EventScheduler.create", 117) },
				Config:      triggeredConfig(g, triggeredBody("tfacc-none", g.Username, "bootup", "true", "")),
				ExpectError: regexp.MustCompile(`Creating DSM triggered task`),
				Check:       triggeredGone(g, "tfacc-none"),
			},
		},
	})
}

func TestTaskTriggeredScriptOwners(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             triggeredGone(f, "tfacc-er"),
		Steps: []resource.TestStep{
			{
				// DSM stores any uid and name; the provider looks the user up.
				Config:      triggeredConfig(f, triggeredBody("tfacc-er", "tfacc-nobody", "bootup", "true", "")),
				ExpectError: regexp.MustCompile(`No such user`),
			},
			{
				Config: triggeredConfig(f, triggeredBody("tfacc-er", "root", "bootup", "true", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					triggeredIs(f, "tfacc-er", map[string]any{"owner": map[string]string{"0": "root"}}),
					func(*terraform.State) error {
						if f.Calls("SYNO.Core.EventScheduler.Root.create") != 1 || f.Calls("SYNO.Core.User.PasswordConfirm.auth") != 1 {
							return fmt.Errorf("root create not sent through .Root with a confirmation")
						}

						return nil
					},
				),
			},
			{
				Config: triggeredConfig(f, triggeredBody("tfacc-er", f.Username, "bootup", "true", "")),
				Check:  triggeredIs(f, "tfacc-er", map[string]any{"owner": map[string]string{"1026": f.Username}}),
			},
		},
	})

	if n := f.Calls("SYNO.Core.EventScheduler.create"); n != 0 {
		t.Fatalf("plain create sent %d times, want 0", n)
	}
}

// DSM drops a deleted task from the dependencies of other tasks, those outside
// Terraform included.
func TestTaskTriggeredScriptDeleteWithDependents(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: triggeredConfig(f, triggeredBody("tfacc-dep", f.Username, "bootup", "true", ""))},
			{
				// A task outside Terraform depends on it: the delete goes
				// ahead all the same.
				PreConfig: func() {
					f.AddTriggeredTask("tfacc-other", f.Username, "1026", "true")
					f.SetTriggeredDepends("tfacc-other", "tfacc-dep")
				},
				Config: acctest.FakeConfig(f, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					triggeredGone(f, "tfacc-dep"),
					triggeredIs(f, "tfacc-other", map[string]any{"depend_on_task": ""}),
				),
			},
		},
	})
}

// DSM stores any event and any dependency, so the provider writes them as they
// are configured.
func TestTaskTriggeredScriptAnyEventAndDependency(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             triggeredGone(f, "tfacc-any"),
		Steps: []resource.TestStep{{
			Config: triggeredConfig(f, triggeredBody("tfacc-any", f.Username, "startup", "true", `  depends_on_tasks = ["tfacc-any", "tfacc-none"]`)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(triggeredAddr, "event", "startup"),
				triggeredIs(f, "tfacc-any", map[string]any{"event": "startup", "depend_on_task": "[tfacc-any][tfacc-none]"}),
			),
		}},
	})
}

func TestTaskTriggeredScriptValidation(t *testing.T) {
	t.Parallel()

	f := taskFake(t)

	for _, tc := range []struct{ body, want string }{
		{triggeredBody("tfacc-v", "u", "bootup", "true", `  depends_on_tasks = ["a][b"]`), `without \]\[`},
		{triggeredBody("tfacc-[v][w]", "u", "bootup", "true", ""), `must not contain`},
		{triggeredBody("tfacc-v", "u", "bootup", "printf '%s' x", ""), `Script not storable`},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      triggeredConfig(f, tc.body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// DSM limits only a scheduled task's script, stores a name with brackets, and
// keeps a notification without addresses.
func TestTaskTriggeredScriptStoresWhatDSMDoes(t *testing.T) {
	t.Parallel()

	f := taskFake(t)
	script := strings.Repeat("true;", 4000)
	name := "tfacc-[" + strings.Repeat("l", 130) + "]"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             triggeredGone(f, name),
		Steps: []resource.TestStep{{
			Config: triggeredConfig(f, triggeredBody(name, f.Username, "bootup", script, `  notification = { emails = [] }`)),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(triggeredAddr, "notification.emails.#", "0"),
				triggeredIs(f, name, map[string]any{"operation": script, "notify_enable": true, "notify_mail": ""}),
			),
		}},
	})
}
