package container_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// slow is a compose file whose build takes the fake longer than the 1 s
// timeouts below.
const slow = "services:\n  app:\n    image: alpine:3.20\n    healthcheck:\n      test: [\"CMD\", \"true\"]\n"

func containersRun(f *dsmfake.Fake, name string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if p, _ := f.FindContainerProject(name); p.Running != want {
			return fmt.Errorf("project %s has containers running %v, want %v", name, p.Running, want)
		}

		return nil
	}
}

// A rebuild of a running project whose reply was lost, and which DSM never
// ran, is an error: the project still reads as running, but updated_at did
// not move. Nothing counts as built, and the next apply builds.
func TestContainerProjectLostBuildNotRun(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.build", 119) },
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`(?s)Building DSM container project.*119`),
			},
			{
				Config: contentConfig(f, appV2, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("built_content_sha256"), knownvalue.StringExact(sum(appV2))),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					calls(f, "build", 3),
					calls(f, "update", 1),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
				),
			},
		},
	})
}

// A rebuild_triggers change whose build fails keeps the old triggers in
// state, so the next apply builds again.
func TestContainerProjectFailedTriggerRebuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	pull := func(n string) string { return contentConfig(f, appV1, "  rebuild_triggers = { pull = \""+n+"\" }\n") }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: pull("1"), Check: calls(f, "build", 1)},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.build", 2201) },
				Config:      pull("2"),
				ExpectError: regexp.MustCompile(`(?s)Building DSM container project.*Build of Container Manager project "tfacc-p" failed`),
			},
			{
				Config: pull("2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("rebuild_triggers").AtMapKey("pull"), knownvalue.StringExact("2")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(calls(f, "build", 3), resource.TestCheckResourceAttr(addr, "rebuild_triggers.pull", "2")),
			},
		},
	})
}

// A create whose build worked but whose final read failed is in state with
// the build recorded and a warning, not tainted: a replacement would delete a
// healthy project's containers and images. The next plan reads it and has
// nothing to do.
func TestContainerProjectCreateUnreadAfterBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.BeforeContainerCall("build", func() { f.FailOnce("SYNO.Docker.Project.list", 100) })
				},
				Config: contentConfig(f, appV1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
				),
			},
			{
				Config: contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "build", 1), calls(f, "delete", 0)),
			},
		},
	})
}

// A create whose build worked, and whose final read found the project but
// failed to read its compose content, is saved with a warning, as when the
// list read fails: the next plan reads it and has nothing to do.
func TestContainerProjectCreateContentUnreadAfterBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.BeforeContainerCall("build", func() {
						f.BeforeContainerCall("list", func() { f.FailOnce("SYNO.Docker.Project.get", 100) })
					})
				},
				Config: contentConfig(f, appV1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
				),
			},
			{
				Config: contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(calls(f, "build", 1), calls(f, "delete", 0)),
			},
		},
	})
}

// A create whose final read gets an answer without the project is an error:
// the project DSM built is gone.
func TestContainerProjectCreateGoneAfterBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		// The compose file the provider wrote stays: the project left
		// state with the refresh that found it gone.
		CheckDestroy: projectGone(f, project),
		Steps: []resource.TestStep{{
			PreConfig: func() {
				f.BeforeContainerCall("build", func() {
					f.BeforeContainerCall("list", func() { f.RemoveContainerProject(project) })
				})
			},
			Config:      contentConfig(f, appV1, ""),
			ExpectError: regexp.MustCompile(`(?s)Reading DSM container project after the change.*no longer lists`),
		}},
	})
}

// Only a read that failed spares a create's build from the taint: when the
// final read gets an answer that lists the project under another id, or not
// at all, the create is an error and the project is saved as tainted, so the
// next apply replaces it.
func TestContainerProjectCreateReplacedAfterBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	var first string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.BeforeContainerCall("build", func() {
						f.BeforeContainerCall("list", func() {
							p, _ := f.FindContainerProject(project)
							first = p.ID
							f.ReplaceContainerProject(project)
						})
					})
				},
				Config:      contentConfig(f, appV1, ""),
				ExpectError: regexp.MustCompile(`(?s)Reading DSM container project after the change.*under another id`),
			},
			{
				// The id state holds is DSM's again: the project is there,
				// and tainted.
				PreConfig: func() { f.SetContainerProjectID(project, first) },
				Config:    contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "delete", 1)),
			},
		},
	})
}

// A rebuild that fails leaves BUILD_FAILED and the old containers running.
// running = false stops them, though the status stays; running = true then
// builds, because a start would not clear BUILD_FAILED.
func TestContainerProjectFailedRebuildStops(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	stopped := "  running = false\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				Config:      contentConfig(f, broken, ""),
				ExpectError: regexp.MustCompile(`pull access denied`),
			},
			{
				PreConfig: func() {
					if p, _ := f.FindContainerProject(project); p.Status != "BUILD_FAILED" || !p.Running {
						t.Errorf("after the failed rebuild, the project is %s with containers running %v", p.Status, p.Running)
					}
				},
				Config: contentConfig(f, broken, stopped),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("built_content_sha256"), knownvalue.Null()),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "BUILD_FAILED"),
					containersRun(f, project, false),
					calls(f, "stop", 1),
					resource.TestCheckResourceAttr(addr, "status", "BUILD_FAILED"),
				),
			},
			{
				// Stopped: nothing more to do, though DSM still shows
				// BUILD_FAILED.
				Config:   contentConfig(f, broken, stopped),
				PlanOnly: true,
			},
			{
				Config: contentConfig(f, appV1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					containersRun(f, project, true),
					calls(f, "build", 3),
					calls(f, "start", 0),
				),
			},
			{
				// BUILD_FAILED from a build outside Terraform, with the content
				// unchanged: a build, not a start, clears it.
				PreConfig: func() { f.SetContainerStatus(project, "BUILD_FAILED") },
				Config:    contentConfig(f, appV1, ""),
				Check:     resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "build", 4), calls(f, "start", 0)),
			},
		},
	})
}

// A rebuild_triggers change made while the project is stopped is built when
// it runs again.
func TestContainerProjectTriggersWhileStopped(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	config := func(running bool, pull string) string {
		return contentConfig(f, appV1, fmt.Sprintf("  running = %t\n  rebuild_triggers = { pull = %q }\n", running, pull))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: config(true, "1")},
			{Config: config(false, "1"), Check: resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "STOPPED"), calls(f, "stop", 1))},
			{
				Config: config(false, "2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "STOPPED"),
					resource.TestCheckNoResourceAttr(addr, "built_content_sha256"),
					calls(f, "build", 1),
				),
			},
			{
				Config: config(true, "2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
					calls(f, "build", 2),
					calls(f, "start", 0),
				),
			},
		},
	})
}

// A path change replaces the project, also when the new path is unknown
// until apply.
func TestContainerProjectPathReplaces(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddFolder("/tfacc-s/two")
	f.AddFolder("/tfacc-s/three")

	at := func(dir string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "dir" {
  input = %q
}

resource "synology_container_project" "test" {
  name    = "tfacc-p"
  path    = terraform_data.dir.output
  content = %q
}
`, dir, appV1))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				Config: projectConfig(f, fmt.Sprintf("  path    = %q\n  content = %q\n", "/tfacc-s/two", appV1)),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(addr, "path", "/tfacc-s/two"), fileGone(f, compose)),
			},
			{Config: at("/tfacc-s/two")},
			{
				Config: at("/tfacc-s/three"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("path")),
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(addr, "path", "/tfacc-s/three"),
			},
		},
	})
}

// running unknown at plan time plans a possible build, and the apply does
// what the value turns out to be.
func TestContainerProjectRunningUnknown(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	config := func(running bool) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "running" {
  input = %t
}

resource "synology_container_project" "test" {
  name    = "tfacc-p"
  path    = %q
  content = %q
  running = terraform_data.running.output
}
`, running, folder, appV1))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{
				Config: config(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("built_content_sha256")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "build", 1)),
			},
			{
				Config: config(false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("built_content_sha256")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "STOPPED"),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
					calls(f, "build", 1),
					calls(f, "stop", 1),
				),
			},
		},
	})
}

// A start DSM answers with "no containers" is an error that shows no log:
// DSM writes none for it, and the one it keeps is an older build's.
func TestContainerProjectStartWithoutContainers(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig: func() {
					f.SetContainerStatus(project, "STOPPED")
					f.FailOnce("SYNO.Docker.Project.start", 2202)
				},
				Config:      contentConfig(f, appV1, ""),
				ExpectError: regexp.MustCompile(`(?s)Starting DSM container project.*no\s+containers\s+to\s+start`),
			},
		},
	})

	if n := f.Calls("SYNO.Docker.Project.log"); n != 0 {
		t.Fatalf("log read %d times after a start without containers", n)
	}
}

// Delete: a lost reply is decided by reading, "no such project" means done,
// a compose file another project uses now stays, and a project that stays
// building is not deleted.
func TestContainerProjectDeleteOutcomes(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	for _, dir := range []string{"/tfacc-s/b", "/tfacc-s/c", "/tfacc-s/d"} {
		f.AddFolder(dir)
	}

	config := func(names ...string) string {
		body := ""
		for _, n := range names {
			body += fmt.Sprintf("resource \"synology_container_project\" %q {\n  name    = \"tfacc-%s\"\n  path    = \"/tfacc-s/%s\"\n  content = %q\n}\n", n, n, n, appV1)
		}

		return acctest.FakeConfig(f, body)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("b", "c", "d")},
			{
				// The reply is lost after DSM deleted it.
				PreConfig: func() { f.FailAfterOnce("SYNO.Docker.Project.delete", 100) },
				Config:    config("c", "d"),
				Check:     resource.ComposeAggregateTestCheckFunc(projectGone(f, "tfacc-b"), fileGone(f, "/tfacc-s/b/compose.yaml")),
			},
			{
				// Deleted outside Terraform just before; another project
				// takes the folder, with the same compose file.
				PreConfig: func() {
					f.BeforeContainerCall("delete", func() {
						f.RemoveContainerProject("tfacc-c")
						f.AddContainerProject("tfacc-other", "/tfacc-s/c", appV1, "RUNNING", false)
					})
				},
				Config: config("d"),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectGone(f, "tfacc-c"),
					fileHolds(f, "/tfacc-s/c/compose.yaml", appV1),
				),
			},
			{
				PreConfig:   func() { f.SetContainerStatus("tfacc-d", "BUILDING") },
				Config:      config(),
				ExpectError: regexp.MustCompile(`(?s)Waiting for DSM container project.*still building`),
			},
			{
				PreConfig: func() { f.SetContainerStatus("tfacc-d", "RUNNING") },
				Config:    config(),
				Check:     projectGone(f, "tfacc-d"),
			},
		},
	})
}

// A create whose build outlasts the create timeout leaves the project in
// state, tainted, so the next apply replaces it.
func TestContainerProjectCreateBuildTimesOut(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				Config:      contentConfig(f, slow, "  timeouts {\n    create = \"1s\"\n  }\n"),
				ExpectError: regexp.MustCompile(`(?s)Building DSM container project.*saved as tainted`),
			},
			{
				Config: contentConfig(f, slow, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: projectIs(f, project, "RUNNING"),
			},
		},
	})
}

// An update whose build outlasts the update timeout keeps the write on
// record, so destroy still deletes the compose file.
func TestContainerProjectUpdateBuildTimesOut(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				Config:      contentConfig(f, slow, "  timeouts {\n    update = \"1s\"\n  }\n"),
				ExpectError: regexp.MustCompile(`Building DSM container project`),
			},
			{
				PreConfig: func() { f.SetContainerStatus(project, "RUNNING") },
				Config:    acctest.FakeConfig(f, ""),
				Check:     resource.ComposeAggregateTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
			},
		},
	})
}

// An update whose build worked but whose final read failed is an error with
// the build on record, so the next plan has nothing to do.
func TestContainerProjectUpdateUnreadAfterBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	sent := newCalls(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, ""), Check: sent("build", 1)},
			{
				PreConfig: func() {
					f.BeforeContainerCall("build", func() { f.FailOnce("SYNO.Docker.Project.list", 100) })
				},
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`Reading DSM container project after the change`),
			},
			{
				Config: contentConfig(f, appV2, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectEmptyPlan(),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					sent("build", 1),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
					resource.TestCheckResourceAttr(addr, "written_content_sha256", sum(appV2)),
				),
			},
		},
	})
}

// An update whose write DSM took, but which could not be read back, keeps the
// write on record too.
func TestContainerProjectUpdateWriteUnread(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig: func() {
					f.AfterContainerCall("update", func() { f.FailOnce("SYNO.Docker.Project.get", 103) })
				},
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`Reading DSM after the change`),
			},
			{
				Config: acctest.FakeConfig(f, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
			},
		},
	})
}

// Under BUILD_FAILED with the old containers running, running = false plans a
// stop only while built_content_sha256 is known. A stop DSM refuses keeps it,
// so the next plan stops again instead of being empty while the containers
// run.
func TestContainerProjectFailedStopUnderBuildFailedRetried(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	stopped := "  running = false\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				// The rebuild fails: BUILD_FAILED, old containers running.
				Config:      contentConfig(f, broken, ""),
				ExpectError: regexp.MustCompile(`pull access denied`),
			},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.stop", 2101) },
				Config:      contentConfig(f, broken, stopped),
				ExpectError: regexp.MustCompile(`Stopping DSM container project`),
			},
			{
				// The containers still run, so the stop is planned again.
				Config: contentConfig(f, broken, stopped),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(containersRun(f, project, false), calls(f, "stop", 2)),
			},
		},
	})
}

// A rebuild_triggers change applied with running = false, whose stop fails,
// keeps the old triggers: after a later stop works, running = true still
// builds, instead of starting what the old triggers built.
func TestContainerProjectFailedStopKeepsTriggers(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	config := func(running bool, pull string) string {
		return contentConfig(f, appV1, fmt.Sprintf("  running = %t\n  rebuild_triggers = { pull = %q }\n", running, pull))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: config(true, "1")},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.stop", 2101) },
				Config:      config(false, "2"),
				ExpectError: regexp.MustCompile(`Stopping DSM container project`),
			},
			{Config: config(false, "2"), Check: resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "STOPPED"), calls(f, "stop", 2))},
			{
				Config: config(true, "2"),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					calls(f, "build", 2),
					calls(f, "start", 0),
				),
			},
		},
	})
}
