package container_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	appV1   = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
	appV2   = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"86400\"]\n"
	broken  = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
	addr    = "synology_container_project.test"
	project = "tfacc-p"
	folder  = "/tfacc-s/app"
	compose = folder + "/compose.yaml"
)

func containerFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}
	f.AddFolder(folder)

	return f
}

func projectConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_container_project\" \"test\" {\n  name = \""+project+"\"\n"+body+"\n}\n")
}

// contentConfig is a project in content mode in folder, with more lines.
func contentConfig(f *dsmfake.Fake, content, more string) string {
	return projectConfig(f, fmt.Sprintf("  path    = %q\n  content = %q\n%s", folder, content, more))
}

func sum(s string) string {
	digest := sha256.Sum256([]byte(s))
	return hex.EncodeToString(digest[:])
}

func projectIs(f *dsmfake.Fake, name, status string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		p, ok := f.FindContainerProject(name)
		if !ok {
			return fmt.Errorf("no project %s", name)
		}

		if p.Status != status {
			return fmt.Errorf("project %s is %s, want %s", name, p.Status, status)
		}

		return nil
	}
}

func projectGone(f *dsmfake.Fake, name string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, ok := f.FindContainerProject(name); ok {
			return fmt.Errorf("project %s still exists", name)
		}

		return nil
	}
}

func fileHolds(f *dsmfake.Fake, p, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, ok := f.FileContent(p)
		if !ok {
			return fmt.Errorf("no file at %s", p)
		}

		if string(got) != want {
			return fmt.Errorf("%s holds %q, want %q", p, got, want)
		}

		return nil
	}
}

func fileGone(f *dsmfake.Fake, p string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.PathExists(p) {
			return fmt.Errorf("%s still exists", p)
		}

		return nil
	}
}

func calls(f *dsmfake.Fake, method string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.Calls("SYNO.Docker.Project." + method); n != want {
			return fmt.Errorf("%s sent %d times, want %d", method, n, want)
		}

		return nil
	}
}

// newCalls checks how many SYNO.Docker.Project calls a step sent, without
// counting those of the steps before it: each check of a method starts over.
func newCalls(f *dsmfake.Fake) func(method string, want int) resource.TestCheckFunc {
	seen := map[string]int{}

	return func(method string, want int) resource.TestCheckFunc {
		return func(*terraform.State) error {
			total := f.Calls("SYNO.Docker.Project." + method)
			sent := total - seen[method]
			seen[method] = total

			if sent != want {
				return fmt.Errorf("%s sent %d times since it was last checked, want %d", method, sent, want)
			}

			return nil
		}
	}
}

func TestContainerProjectContentLifecycle(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: resource.ComposeTestCheckFunc(
			projectGone(f, project),
			// The provider wrote the compose file and it is unchanged, so it
			// goes; the folder stays.
			fileGone(f, compose),
			func(*terraform.State) error {
				if !f.IsFolder(folder) {
					return fmt.Errorf("the project folder was deleted")
				}

				return nil
			},
		),
		Steps: []resource.TestStep{
			{
				Config: contentConfig(f, appV1, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestMatchResourceAttr(addr, "id", regexp.MustCompile(`^[0-9a-f-]{36}$`)),
					resource.TestCheckResourceAttr(addr, "path", folder),
					resource.TestCheckResourceAttr(addr, "status", "RUNNING"),
					resource.TestCheckResourceAttr(addr, "running", "true"),
					resource.TestCheckResourceAttr(addr, "content", appV1),
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(appV1)),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
					resource.TestCheckNoResourceAttr(addr, "spec"),
					resource.TestCheckNoResourceAttr(addr, "compose_file"),
					projectIs(f, project, "RUNNING"),
					fileHolds(f, compose, appV1),
					calls(f, "build", 1),
				),
			},
			{
				// A content change writes the file and rebuilds.
				Config: contentConfig(f, appV2, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, compose, appV2),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
					calls(f, "update", 1),
					calls(f, "build", 2),
				),
			},
			{
				// An edit outside Terraform shows as a diff ...
				PreConfig:          func() { f.AddFile(compose, []byte("edited in DSM")) },
				Config:             contentConfig(f, appV2, ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// ... and the next apply writes the configured content back
				// and rebuilds: the edit may have been built in DSM.
				Config: contentConfig(f, appV2, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, compose, appV2),
					calls(f, "update", 2),
					calls(f, "build", 3),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateId:     project,
				ImportStateVerify: true,
				// An import cannot know what the provider wrote.
				ImportStateVerifyIgnore: []string{"timeouts", "written_content_sha256"},
			},
			{
				Config:          contentConfig(f, appV2, ""),
				ResourceName:    addr,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

const rendered = `networks:
  lan:
    driver: macvlan
    driver_opts:
      parent: eth0
    ipam:
      config:
        - gateway: 192.0.2.1
          subnet: 192.0.2.0/24
services:
  app:
    command:
      - sleep
      - infinity
    image: alpine:3.20
    networks:
      lan:
        ipv4_address: 192.0.2.10
    stop_grace_period: 10s
x-ratio: 0.5
x-replicas: 2
`

func specConfig(f *dsmfake.Fake, image string) string {
	return projectConfig(f, fmt.Sprintf(`
  path = %q
  spec = {
    services = {
      app = {
        image             = %q
        command           = ["sleep", "infinity"]
        stop_grace_period = "10s"
        networks          = { lan = { ipv4_address = "192.0.2.10" } }
      }
    }
    networks = {
      lan = {
        driver      = "macvlan"
        driver_opts = { parent = "eth0" }
        ipam        = { config = [{ subnet = "192.0.2.0/24", gateway = "192.0.2.1" }] }
      }
    }
    x-replicas = 2
    x-ratio    = 0.5
  }
`, folder, image))
}

// A spec renders to YAML with sorted keys and integers as integers; an edit
// outside Terraform shows as a change of content_sha256.
func TestContainerProjectSpec(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				Config: specConfig(f, "alpine:3.20"),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, compose, rendered),
					resource.TestCheckNoResourceAttr(addr, "content"),
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(rendered)),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(rendered)),
					projectIs(f, project, "RUNNING"),
				),
			},
			{
				// An edit outside Terraform plans an update, which writes the
				// rendering back and rebuilds.
				PreConfig: func() { f.AddFile(compose, []byte("edited in DSM")) },
				Config:    specConfig(f, "alpine:3.20"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectKnownValue(addr, tfjsonpath.New("content_sha256"), knownvalue.StringExact(sum(rendered))),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(fileHolds(f, compose, rendered), calls(f, "build", 2)),
			},
			{
				Config: specConfig(f, "alpine:3.21"),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, compose, strings.Replace(rendered, "alpine:3.20", "alpine:3.21", 1)),
					calls(f, "build", 3),
				),
			},
		},
	})
}

func fileConfig(f *dsmfake.Fake, file, more string) string {
	return projectConfig(f, fmt.Sprintf("  compose_file = %q\n%s", file, more))
}

// compose_file points at a file the provider never writes: create sends it
// back as DSM read it, a change on disk rebuilds without writing, and destroy
// leaves it.
func TestContainerProjectComposeFile(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	file := folder + "/docker-compose.yml"
	crlf := strings.ReplaceAll(appV1, "\n", "\r\n")
	f.AddFile(file, []byte(crlf))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileHolds(f, file, appV2)),
		Steps: []resource.TestStep{
			{
				Config: fileConfig(f, file, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "path", folder),
					resource.TestCheckNoResourceAttr(addr, "content"),
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(crlf)),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(crlf)),
					fileHolds(f, file, crlf),
					fileGone(f, compose),
					projectIs(f, project, "RUNNING"),
				),
			},
			{
				// A change on disk plans a rebuild, which writes nothing.
				PreConfig: func() { f.AddFile(file, []byte(appV2)) },
				Config:    fileConfig(f, file, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(addr, tfjsonpath.New("built_content_sha256")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(appV2)),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
					fileHolds(f, file, appV2),
					calls(f, "build", 2),
					calls(f, "update", 0),
				),
			},
			{
				// A trigger change rebuilds, still without writing.
				Config: fileConfig(f, file, "  rebuild_triggers = { image = \"pull-1\" }\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(calls(f, "build", 3), calls(f, "update", 0)),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Delete.delete"); n != 0 {
		t.Fatalf("File Station deleted something %d times", n)
	}
}

// DSM's create writes the compose file again as DSM read it, and its reading
// replaces bytes that are not UTF-8 with U+FFFD (seen with a Latin-1 "é"). A
// file-mode create refuses such a file before anything is sent, so the file
// keeps its bytes.
func TestContainerProjectComposeFileNotUTF8(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	latin1 := "services:\n  app:\n    image: alpine:3.20\n    environment:\n      NAME: \"caf\xe9\"\n"
	f.AddFile(compose, []byte(latin1))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      fileConfig(f, compose, ""),
			ExpectError: regexp.MustCompile(`(?s)Compose file is not UTF-8.*Save it as UTF-8`),
		}},
	})

	if err := fileHolds(f, compose, latin1)(nil); err != nil {
		t.Fatal(err)
	}

	if n := f.Calls("SYNO.Docker.Project.create"); n != 0 {
		t.Fatalf("create sent %d times", n)
	}
}

// With compose_file, a failed build's output is never read or shown, on
// create or on a rebuild: compose's errors can quote the file, which the
// provider keeps out of state. The error points to the action log.
func TestContainerProjectComposeFileWithholdsOutput(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddFile(compose, []byte(broken))

	withheld := regexp.MustCompile(`(?s)Compose's\s+output\s+is\s+not\s+shown.*Action\s+log`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: fileConfig(f, compose, ""), ExpectError: withheld},
			{
				// Tainted: replaced once the file builds.
				PreConfig: func() { f.AddFile(compose, []byte(appV1)) },
				Config:    fileConfig(f, compose, ""),
				Check:     projectIs(f, project, "RUNNING"),
			},
			{
				PreConfig:   func() { f.AddFile(compose, []byte(broken)) },
				Config:      fileConfig(f, compose, ""),
				ExpectError: withheld,
			},
		},
	})

	if n := f.Calls("SYNO.Docker.Project.log"); n != 0 {
		t.Fatalf("log read %d times; it is never read for a compose file the provider does not write", n)
	}
}

// With compose_file, a start or a stop that compose runs and fails is
// reported without compose's output too, pointing to the action log.
func TestContainerProjectComposeFileWithholdsStartStopOutput(t *testing.T) {
	t.Parallel()

	// One token, so the CLI's line wrapping cannot split it.
	const secret = "tfacc-compose-secret" //nolint:gosec // A marker the test looks for in output, not a credential.

	withheld := regexp.MustCompile(`(?s)Compose's\s+output\s+is\s+not\s+shown.*Action\s+log`)

	for _, tc := range []struct{ action, outside, more string }{
		{action: "start", outside: "STOPPED"},
		{action: "stop", more: "  running = false\n"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			t.Parallel()

			f := containerFake(t)
			f.AddFile(compose, []byte(appV1))

			failed := 0

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             projectGone(f, project),
				// ExpectError cannot tell that text is missing, so the
				// failed action's error is checked here instead.
				ErrorCheck: func(err error) error {
					switch msg := err.Error(); {
					case strings.Contains(msg, secret):
						return fmt.Errorf("the %s error shows compose's output: %w", tc.action, err)
					case !withheld.MatchString(msg):
						return err
					}

					failed++

					return nil
				},
				Steps: []resource.TestStep{
					{Config: fileConfig(f, compose, "")},
					{
						PreConfig: func() {
							if tc.outside != "" {
								f.SetContainerStatus(project, tc.outside)
							}

							f.FailNextContainerAction(project, tc.action, "Error response from daemon: env API_TOKEN="+secret+"\n")
						},
						Config: fileConfig(f, compose, tc.more),
					},
				},
			})

			if failed != 1 {
				t.Fatalf("the %s failed with its output withheld %d times, want once", tc.action, failed)
			}
		})
	}
}

// A file-mode create reads the compose file twice, through Container Manager
// and through File Station. A file that changes between the two reads is
// refused before anything is sent, so DSM never writes the older reading
// back over it.
func TestContainerProjectComposeFileChangedWhileRead(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddFile(compose, []byte(appV1))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{
				Config: fileConfig(f, compose, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() {
						f.AfterContainerCall("get_share_info", func() { f.AddFile(compose, []byte(appV2)) })
					}),
				}},
				ExpectError: regexp.MustCompile(`(?s)Compose\s+file\s+changed\s+while\s+it\s+was\s+read.*changed\s+between\s+two\s+reads`),
			},
			{
				// Nothing was created and the file keeps its new bytes, which
				// the next apply creates the project from.
				PreConfig: func() {
					for _, check := range []resource.TestCheckFunc{calls(f, "create", 0), projectGone(f, project), fileHolds(f, compose, appV2)} {
						if err := check(nil); err != nil {
							t.Errorf("after the refused create: %v", err)
						}
					}
				},
				Config: fileConfig(f, compose, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(appV2)),
					fileHolds(f, compose, appV2),
					projectIs(f, project, "RUNNING"),
				),
			},
		},
	})
}

func TestContainerProjectComposeFileRefusals(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddFile("/tfacc-s/two/docker-compose.yml", []byte(appV1))
	f.AddFile("/tfacc-s/two/compose.yaml", []byte(appV2))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      fileConfig(f, folder+"/compose.yaml", ""),
				ExpectError: regexp.MustCompile(`Compose file is missing`),
			},
			{
				Config:      fileConfig(f, "/tfacc-s/two/docker-compose.yml", ""),
				ExpectError: regexp.MustCompile(`(?s)DSM uses compose.yaml in folder /tfacc-s/two, not\s+docker-compose.yml`),
			},
			{
				Config:      fileConfig(f, folder+"/app.yaml", ""),
				ExpectError: regexp.MustCompile(`Not a compose file name`),
			},
			{
				Config:      fileConfig(f, "/tfacc-s/two/compose.yaml", "  path = \"/tfacc-s/app\"\n"),
				ExpectError: regexp.MustCompile(`path does not match compose_file`),
			},
		},
	})

	if n := f.Calls("SYNO.Docker.Project.create"); n != 0 {
		t.Fatalf("create sent %d times", n)
	}
}

func TestContainerProjectValidation(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	steps := []struct{ body, want string }{
		{"  path = \"/tfacc-s/app\"\n", `Set one compose source`},
		{"  path = \"/tfacc-s/app\"\n  content = \"x\"\n  compose_file = \"/tfacc-s/app/compose.yaml\"\n", `Set one compose source`},
		{"  content = \"x\"\n", `Missing project folder`},
		{"  path = \"tfacc-s/app\"\n  content = \"x\"\n", `Invalid path`},
		{"  path = \"/tfacc-s/app\"\n  spec = [\"not\", \"an\", \"object\"]\n", `spec must be an object`},
		{"  compose_file = \"app/compose.yaml\"\n", `(?s)Invalid compose_file.*absolute, clean path`},
		{"  compose_file = \"/compose.yaml\"\n", `(?s)Invalid compose_file.*must name a shared folder`},
	}

	var tsteps []resource.TestStep
	for _, s := range steps {
		tsteps = append(tsteps, resource.TestStep{Config: projectConfig(f, s.body), PlanOnly: true, ExpectError: regexp.MustCompile(s.want)})
	}

	tsteps = append(tsteps, resource.TestStep{
		Config:      acctest.FakeConfig(f, "resource \"synology_container_project\" \"test\" {\n  name = \"Upper\"\n  path = \"/tfacc-s/app\"\n  content = \"x\"\n}\n"),
		PlanOnly:    true,
		ExpectError: regexp.MustCompile(`Invalid project name`),
	})

	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: tsteps})
}

// Create never takes over a project, a compose file, or another project's
// folder.
func TestContainerProjectCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddContainerProject(project, "/tfacc-s/theirs", appV1, "RUNNING", false)
	f.AddFile("/tfacc-s/hasfile/compose.yaml", []byte(appV2))
	f.AddContainerProject("tfacc-other", "/tfacc-s/other", appV1, "STOPPED", false)
	f.RemovePath("/tfacc-s/other/compose.yaml")

	at := func(dir string) string {
		return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_container_project\" \"test\" {\n  name = \"tfacc-new\"\n  path = %q\n  content = %q\n}\n", dir, appV1))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, ""), ExpectError: regexp.MustCompile(`(?s)already has a project named "tfacc-p".*import`)},
			{Config: at("/tfacc-s/hasfile"), ExpectError: regexp.MustCompile(`(?s)Folder already holds a compose file.*compose_file`)},
			{Config: at("/tfacc-s/missing"), ExpectError: regexp.MustCompile(`Project folder is missing`)},
			{Config: at("/tfacc-s/other"), ExpectError: regexp.MustCompile(`Folder belongs to another project`)},
			{Config: at("/tfacc-nope/app"), ExpectError: regexp.MustCompile(`Shared folder is missing`)},
		},
	})

	if n := f.Calls("SYNO.Docker.Project.create"); n != 2 {
		t.Fatalf("create sent %d times, want 2 (the refusals DSM decides)", n)
	}

	if got, _ := f.FileContent("/tfacc-s/hasfile/compose.yaml"); string(got) != appV2 {
		t.Fatalf("the existing compose file was changed")
	}
}

// running = false creates without a build and stops; true builds when the
// content changed since the last build, and otherwise starts.
func TestContainerProjectRunning(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	stopped := "  running = false\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{
				Config: contentConfig(f, appV1, stopped),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "CREATED"),
					resource.TestCheckResourceAttr(addr, "status", "CREATED"),
					resource.TestCheckNoResourceAttr(addr, "built_content_sha256"),
					calls(f, "build", 0),
				),
			},
			{
				Config: contentConfig(f, appV1, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "build", 1)),
			},
			{
				Config: contentConfig(f, appV1, stopped),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "STOPPED"),
					resource.TestCheckResourceAttr(addr, "status", "STOPPED"),
					calls(f, "stop", 1),
				),
			},
			{
				Config: contentConfig(f, appV1, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "start", 1), calls(f, "build", 1)),
			},
			{
				// Stopped in DSM: the plan starts it again.
				PreConfig:          func() { f.SetContainerStatus(project, "STOPPED") },
				Config:             contentConfig(f, appV1, ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: contentConfig(f, appV1, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), calls(f, "start", 2)),
			},
			{
				// A change while stopped is written, not built, and nothing
				// counts as built any more ...
				Config: contentConfig(f, appV2, stopped),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "STOPPED"),
					fileHolds(f, compose, appV2),
					resource.TestCheckNoResourceAttr(addr, "built_content_sha256"),
					calls(f, "build", 1),
				),
			},
			{
				// ... and built once the project runs again.
				Config: contentConfig(f, appV2, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
					calls(f, "build", 2),
					calls(f, "start", 2),
				),
			},
		},
	})
}

// A failed build shows the end of compose's output. After a create, the
// project is saved tainted and replaced; after an update, the next plan
// builds again.
func TestContainerProjectFailedBuild(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	var failedID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{
				Config:      contentConfig(f, broken, ""),
				ExpectError: regexp.MustCompile(`(?s)Build of Container Manager project "tfacc-p" failed.*pull access denied for\s+registry.invalid/alpine:3.20.*saved as tainted`),
			},
			{
				PreConfig: func() {
					p, _ := f.FindContainerProject(project)
					failedID = p.ID
				},
				Config: contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					func(*terraform.State) error {
						if p, _ := f.FindContainerProject(project); p.ID == failedID {
							return fmt.Errorf("the failed project was kept")
						}

						return nil
					},
				),
			},
			{
				Config:      contentConfig(f, broken, ""),
				ExpectError: regexp.MustCompile(`(?s)Building DSM container project.*pull access denied`),
			},
			{
				Config:             contentConfig(f, broken, ""),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: contentConfig(f, appV1, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "RUNNING"), fileHolds(f, compose, appV1)),
			},
		},
	})
}

// A write whose reply is lost is decided by reading DSM, never sent again.
func TestContainerProjectLostReplies(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Docker.Project.create", 100) },
				Config:      contentConfig(f, appV1, ""),
				ExpectError: regexp.MustCompile(`created, but the reply was lost`),
			},
			{
				// Saved tainted: replaced.
				Config: contentConfig(f, appV1, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(calls(f, "create", 2), calls(f, "delete", 1), projectIs(f, project, "RUNNING")),
			},
			{
				PreConfig: func() {
					f.FailAfterOnce("SYNO.Docker.Project.update", 100)
					f.FailAfterOnce("SYNO.Docker.Project.build", 100)
				},
				Config: contentConfig(f, appV2, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					calls(f, "update", 1),
					calls(f, "build", 2),
					fileHolds(f, compose, appV2),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
				),
			},
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Docker.Project.stop", 100) },
				Config:    contentConfig(f, appV2, "  running = false\n"),
				Check:     resource.ComposeAggregateTestCheckFunc(calls(f, "stop", 1), projectIs(f, project, "STOPPED")),
			},
			{
				// An unknown outcome DSM did not act on is an error, and the
				// write is not repeated.
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.start", 119) },
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`(?s)Starting DSM container project.*119`),
			},
			{
				Config: contentConfig(f, appV2, ""),
				Check:  resource.ComposeAggregateTestCheckFunc(calls(f, "start", 2), projectIs(f, project, "RUNNING")),
			},
		},
	})
}

func TestContainerProjectReplacedOutside(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	config := contentConfig(f, appV1, "")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.ReplaceContainerProject(project) },
				Config:      config,
				ExpectError: regexp.MustCompile(`replaced outside Terraform`),
			},
			{
				// A project deleted outside Terraform is created again: DSM left
				// the compose file, which holds what the create writes.
				PreConfig: func() { f.RemoveContainerProject(project) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					projectIs(f, project, "RUNNING"),
					fileHolds(f, compose, appV1),
					resource.TestCheckResourceAttr(addr, "written_content_sha256", sum(appV1)),
				),
			},
			{
				// The file edited meanwhile is someone's work: refused.
				PreConfig: func() {
					f.RemoveContainerProject(project)
					f.AddFile(compose, []byte("edited in DSM"))
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`Folder already holds a compose file`),
			},
		},
	})
}

// Destroy leaves a compose file that changed since the provider wrote it.
func TestContainerProjectDeleteLeavesChangedFile(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig: func() { f.AddFile(compose, []byte("edited in DSM")) },
				Config:    acctest.FakeConfig(f, ""),
				Check:     resource.ComposeAggregateTestCheckFunc(projectGone(f, project), fileHolds(f, compose, "edited in DSM")),
			},
		},
	})
}

// An imported project is saved in content mode; a configuration using
// compose_file, or spec whose rendering matches the file byte for byte (as
// DSM's file here does), switches in place and writes nothing.
func TestContainerProjectImportSwitchesInPlace(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddContainerProject("tfacc-spec", "/tfacc-s/spec", "services:\n  app:\n    image: alpine:3.20\n", "RUNNING", false)
	f.AddContainerProject("tfacc-file", "/tfacc-s/file", appV1, "RUNNING", false)

	config := acctest.FakeConfig(f, `
import {
  to = synology_container_project.spec
  id = "tfacc-spec"
}

import {
  to = synology_container_project.file
  identity = {
    name = "tfacc-file"
  }
}

resource "synology_container_project" "spec" {
  name = "tfacc-spec"
  path = "/tfacc-s/spec"
  spec = { services = { app = { image = "alpine:3.20" } } }
}

resource "synology_container_project" "file" {
  name         = "tfacc-file"
  compose_file = "/tfacc-s/file/compose.yaml"
}
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config,
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectResourceAction("synology_container_project.spec", plancheck.ResourceActionUpdate),
				plancheck.ExpectResourceAction("synology_container_project.file", plancheck.ResourceActionUpdate),
			}},
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckNoResourceAttr("synology_container_project.spec", "content"),
				resource.TestCheckResourceAttr("synology_container_project.file", "path", "/tfacc-s/file"),
				calls(f, "update", 0),
				calls(f, "build", 0),
				calls(f, "create", 0),
			),
		}},
	})
}

// While DSM builds a project, every write waits, and gives up with an error
// once the read-back budget runs out.
func TestContainerProjectBusy(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig:   func() { f.SetContainerStatus(project, "BUILDING") },
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`still building`),
			},
			{
				PreConfig: func() { f.SetContainerStatus(project, "RUNNING") },
				Config:    contentConfig(f, appV2, ""),
				Check:     fileHolds(f, compose, appV2),
			},
		},
	})

	if n := f.Calls("SYNO.Docker.Project.update"); n != 1 {
		t.Fatalf("update sent %d times, want 1", n)
	}
}

// A project whose compose file is gone cannot be updated, so with content it
// is replaced, which writes the file again.
func TestContainerProjectComposeFileGone(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig: func() { f.RemovePath(compose) },
				Config:    contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(fileHolds(f, compose, appV1), projectIs(f, project, "RUNNING")),
			},
		},
	})
}

// A compose file managed by synology_filestation_file in the same
// configuration: with its hash in rebuild_triggers, one apply rewrites the
// file and rebuilds the project, and the next plan is empty.
func TestContainerProjectComposeFileManagedAlongside(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	config := func(content string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_file" "compose" {
  path    = "/tfacc-s/app/compose.yaml"
  content = %q
}

resource "synology_container_project" "test" {
  name             = "tfacc-p"
  compose_file     = synology_filestation_file.compose.path
  rebuild_triggers = { compose = sha256(synology_filestation_file.compose.content) }
}
`, content))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				Config: config(appV1),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV1)),
					resource.TestCheckNoResourceAttr(addr, "written_content_sha256"),
					calls(f, "build", 1),
				),
			},
			{
				Config: config(appV2),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileHolds(f, compose, appV2),
					resource.TestCheckResourceAttr(addr, "content_sha256", sum(appV2)),
					resource.TestCheckResourceAttr(addr, "built_content_sha256", sum(appV2)),
					calls(f, "build", 2),
					calls(f, "update", 0),
				),
			},
		},
	})
}

// A write DSM acknowledges but never applies is an error, not a success.
func TestContainerProjectIgnoredWrites(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Project.update") },
				Config:      contentConfig(f, appV2, ""),
				ExpectError: regexp.MustCompile(`DSM accepted the change, but did not show it`),
			},
			{
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Project.stop") },
				Config:      contentConfig(f, appV2, "  running = false\n"),
				ExpectError: regexp.MustCompile(`(?s)Stopping DSM container project.*reply has no\s+log`),
			},
			{
				Config: contentConfig(f, appV2, "  running = false\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(projectIs(f, project, "STOPPED"), fileHolds(f, compose, appV2)),
			},
		},
	})
}

// Content unknown until apply is recorded as written all the same, so destroy
// deletes the compose file.
func TestContainerProjectContentUnknown(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "compose" {
  input = %q
}

resource "synology_container_project" "test" {
  name    = "tfacc-p"
  path    = "/tfacc-s/app"
  content = terraform_data.compose.output
}
`, appV1)),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
				plancheck.ExpectUnknownValue(addr, tfjsonpath.New("written_content_sha256")),
			}},
			Check: resource.TestCheckResourceAttr(addr, "written_content_sha256", sum(appV1)),
		}},
	})
}

// A name DSM refuses, though it passed the provider's own check, is DSM's
// refusal, and nothing is saved.
func TestContainerProjectNameRefusedByDSM(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.FailOnce("SYNO.Docker.Project.create", 2206) },
			Config:      contentConfig(f, appV1, ""),
			ExpectError: regexp.MustCompile(`DSM refused the project name`),
		}},
	})
}

// A create DSM acknowledged but that cannot be read back is saved from the
// create's own reply, tainted. The replacement deletes the project and the
// compose file, and creates both again.
func TestContainerProjectCreateUnread(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	sent := newCalls(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             resource.ComposeTestCheckFunc(projectGone(f, project), fileGone(f, compose)),
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					f.AfterContainerCall("create", func() { f.FailOnce("SYNO.Docker.Project.get", 103) })
				},
				Config:      contentConfig(f, appV1, ""),
				ExpectError: regexp.MustCompile(`(?s)Reading DSM container project after create.*saved as tainted`),
			},
			{
				Config: contentConfig(f, appV1, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(addr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(sent("create", 2), sent("delete", 1), projectIs(f, project, "RUNNING")),
			},
		},
	})
}

// An update of a project that went after the plan is refused: there is
// nothing to update, and only a plan can create it again.
func TestContainerProjectUpdateGoneAfterPlan(t *testing.T) {
	t.Parallel()

	f := containerFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: contentConfig(f, appV1, "")},
			{
				Config: contentConfig(f, appV2, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.RemoveContainerProject(project) }),
				}},
				ExpectError: regexp.MustCompile(`Container project is missing on DSM`),
			},
		},
	})
}

// In a compose_file project, an update refuses a file DSM no longer uses,
// because another name took precedence, and one that is gone.
func TestContainerProjectComposeFileUpdateRefusals(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	file := folder + "/docker-compose.yml"
	f.AddFile(file, []byte(appV1))

	sent := newCalls(f)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             projectGone(f, project),
		Steps: []resource.TestStep{
			{Config: fileConfig(f, file, ""), Check: sent("build", 1)},
			{
				PreConfig:   func() { f.AddFile(compose, []byte(appV2)) },
				Config:      fileConfig(f, file, ""),
				ExpectError: regexp.MustCompile(`Error: DSM uses another compose file`),
			},
			{
				PreConfig: func() {
					f.RemovePath(compose)
					f.RemovePath(file)
				},
				Config:      fileConfig(f, file, ""),
				ExpectError: regexp.MustCompile(`Error: Compose file is missing`),
			},
			{
				// Neither built: the containers run what they ran.
				PreConfig: func() { f.AddFile(file, []byte(appV1)) },
				Config:    fileConfig(f, file, ""),
				Check:     resource.ComposeAggregateTestCheckFunc(sent("build", 0), projectIs(f, project, "RUNNING")),
			},
		},
	})
}
