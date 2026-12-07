package container_test

import (
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// macvlan runs one container on a macvlan network in the documentation range.
const macvlan = `services:
  app:
    image: alpine:3.20
    command: ["sleep", "infinity"]
    networks:
      lan:
        ipv4_address: 192.0.2.10
networks:
  lan:
    driver: macvlan
    driver_opts:
      parent: eth0
    ipam:
      config:
        - subnet: 192.0.2.0/24
          gateway: 192.0.2.1
`

type accProjects struct {
	share, volume  string
	content        string
	image          string
	fileContent    string
	stoppedContent string
	stoppedRunning bool
	broken         bool
}

func (a accProjects) config() string {
	broken := ""
	if a.broken {
		broken = `
resource "synology_filestation_folder" "broken" {
  path                = "/${synology_share.test.name}/broken"
  deletion_protection = false
}

resource "synology_container_project" "broken" {
  name    = "${synology_share.test.name}-broken"
  path    = synology_filestation_folder.broken.path
  content = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
}
`
	}

	return acctest.LiveConfig(fmt.Sprintf(`
resource "synology_share" "test" {
  name                = %q
  volume              = %q
  recycle_bin         = false
  deletion_protection = false
}

resource "synology_filestation_folder" "content" {
  path                = "/${synology_share.test.name}/content"
  deletion_protection = false
}

resource "synology_filestation_folder" "spec" {
  path                = "/${synology_share.test.name}/spec"
  deletion_protection = false
}

resource "synology_filestation_folder" "file" {
  path                = "/${synology_share.test.name}/file"
  deletion_protection = false
}

resource "synology_filestation_folder" "stopped" {
  path                = "/${synology_share.test.name}/stopped"
  deletion_protection = false
}

resource "synology_container_project" "content" {
  name    = "${synology_share.test.name}-content"
  path    = synology_filestation_folder.content.path
  content = %q
}

resource "synology_container_project" "spec" {
  name = "${synology_share.test.name}-spec"
  path = synology_filestation_folder.spec.path
  spec = {
    services = {
      app = {
        image   = %q
        command = ["sleep", "infinity"]
      }
    }
  }
}

resource "synology_filestation_file" "compose" {
  path    = "${synology_filestation_folder.file.path}/compose.yaml"
  content = %q
}

resource "synology_container_project" "file" {
  name             = "${synology_share.test.name}-file"
  compose_file     = synology_filestation_file.compose.path
  rebuild_triggers = { compose = sha256(synology_filestation_file.compose.content) }
}

resource "synology_container_project" "stopped" {
  name    = "${synology_share.test.name}-stopped"
  path    = synology_filestation_folder.stopped.path
  content = %q
  running = %t
}

data "synology_container_projects" "all" {
  depends_on = [
    synology_container_project.content,
    synology_container_project.spec,
    synology_container_project.file,
    synology_container_project.stopped,
  ]
}
%s`, a.share, a.volume, a.content, a.image, a.fileContent, a.stoppedContent, a.stoppedRunning, broken))
}

// dsmRunning checks how many of a project's containers run on DSM.
func dsmRunning(c *client.Client, name string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()

		p, found, err := dsmcontainer.Find(ctx, c, name)
		if err != nil || !found {
			return fmt.Errorf("project %s: found %v, %v", name, found, err)
		}

		full, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return err
		}

		if full.Running == nil || *full.Running != want {
			return fmt.Errorf("project %s has %v containers running on DSM, want %d", name, full.Running, want)
		}

		return nil
	}
}

// dsmProject checks a project with the test's own client: its status, and
// its compose content when want is set.
func dsmProject(c *client.Client, name, status, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()

		p, found, err := dsmcontainer.Find(ctx, c, name)
		if err != nil || !found {
			return fmt.Errorf("project %s: found %v, %v", name, found, err)
		}

		if dsmStatus := deref(p.Status); dsmStatus != status {
			return fmt.Errorf("project %s is %s on DSM, want %s", name, dsmStatus, status)
		}

		if want == "" {
			return nil
		}

		full, err := dsmcontainer.Get(ctx, c, p.ID)
		if err != nil {
			return err
		}

		if deref(full.Content) != want {
			return fmt.Errorf("project %s holds compose content that differs from the %d bytes expected", name, len(want))
		}

		return nil
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// TestAccContainerProject runs every compose source against DSM: content
// with a macvlan network, spec, and compose_file with the file managed by
// synology_filestation_file in the same configuration; a project created
// stopped and then started; import; a build that fails; a rebuild that
// fails and leaves the old container running under BUILD_FAILED, which
// running = false stops; and a plain stop.
func TestAccContainerProject(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.Shares)
	ctx := context.Background()

	share := acctest.Prefix + token + "-cm"
	v1 := "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
	v2 := "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"86400\"]\n"

	step1 := accProjects{share: share, volume: acctest.ShareVolume(t, c), content: macvlan, image: "alpine:3.20", fileContent: v1, stoppedContent: v1}
	step2 := step1
	step2.content = macvlan + "# changed\n"
	step2.fileContent = v2
	step2.stoppedRunning = true
	broken := step2
	broken.broken = true
	failedRebuild := step2
	failedRebuild.stoppedContent = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
	stopFailed := failedRebuild
	stopFailed.stoppedRunning = false
	stopPlain := step2
	stopPlain.stoppedRunning = false

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy: func(*terraform.State) error {
			for _, suffix := range []string{"content", "spec", "file", "stopped", "broken"} {
				if _, found, err := dsmcontainer.Find(ctx, c, share+"-"+suffix); err != nil || found {
					return fmt.Errorf("project %s-%s: found %v, %v", share, suffix, found, err)
				}
			}

			if _, found, err := dsmshare.Find(ctx, c, share); err != nil || found {
				return fmt.Errorf("shared folder %s: found %v, %v", share, found, err)
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: step1.config(),
				Check: resource.ComposeTestCheckFunc(
					dsmProject(c, share+"-content", dsmcontainer.StatusRunning, macvlan),
					dsmProject(c, share+"-spec", dsmcontainer.StatusRunning, "services:\n  app:\n    command:\n      - sleep\n      - infinity\n    image: alpine:3.20\n"),
					dsmProject(c, share+"-file", dsmcontainer.StatusRunning, v1),
					dsmProject(c, share+"-stopped", dsmcontainer.StatusCreated, ""),
					resource.TestCheckResourceAttr("synology_container_project.content", "status", "RUNNING"),
					resource.TestCheckResourceAttr("synology_container_project.file", "path", "/"+share+"/file"),
					resource.TestCheckResourceAttr("synology_container_project.file", "content_sha256", sum(v1)),
					resource.TestCheckResourceAttr("synology_container_project.file", "built_content_sha256", sum(v1)),
					resource.TestCheckNoResourceAttr("synology_container_project.stopped", "built_content_sha256"),
					resource.TestCheckResourceAttr("synology_container_project.stopped", "status", "CREATED"),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_projects.all", "projects.*", map[string]string{
						"name": share + "-content", "path": "/" + share + "/content", "status": "RUNNING", "is_package": "false",
					}),
					resource.TestCheckTypeSetElemNestedAttrs("data.synology_container_projects.all", "projects.*", map[string]string{
						"name": share + "-stopped", "status": "CREATED",
					}),
				),
			},
			{
				// One apply rewrites the managed compose file and rebuilds
				// its project, changes the macvlan project, and starts the
				// stopped one.
				Config: step2.config(),
				Check: resource.ComposeTestCheckFunc(
					dsmProject(c, share+"-content", dsmcontainer.StatusRunning, step2.content),
					dsmProject(c, share+"-file", dsmcontainer.StatusRunning, v2),
					dsmProject(c, share+"-stopped", dsmcontainer.StatusRunning, ""),
					resource.TestCheckResourceAttr("synology_container_project.content", "built_content_sha256", sum(step2.content)),
					resource.TestCheckResourceAttr("synology_container_project.file", "built_content_sha256", sum(v2)),
					resource.TestCheckResourceAttrSet("synology_container_project.stopped", "built_content_sha256"),
				),
			},
			{
				ResourceName:            "synology_container_project.content",
				ImportState:             true,
				ImportStateId:           share + "-content",
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"timeouts", "written_content_sha256"},
			},
			{
				Config:      broken.config(),
				ExpectError: regexp.MustCompile(`(?s)Build of Container Manager project "` + regexp.QuoteMeta(share) + `-broken" failed.*registry\.invalid.*saved as tainted`),
			},
			{
				// The failed project was saved tainted; leaving it out of the
				// configuration deletes it and the compose file it wrote.
				Config: step2.config(),
				Check: func(*terraform.State) error {
					if _, found, err := dsmcontainer.Find(ctx, c, share+"-broken"); err != nil || found {
						return fmt.Errorf("the failed project is still there: %v, %v", found, err)
					}

					return nil
				},
			},
			{
				Config:      failedRebuild.config(),
				ExpectError: regexp.MustCompile(`(?s)Building DSM container project.*Build of Container Manager project "` + regexp.QuoteMeta(share) + `-stopped" failed.*registry\.invalid`),
			},
			{
				// The failed rebuild left the old container running; the stop
				// stops it, and DSM keeps BUILD_FAILED.
				PreConfig: func() {
					if err := dsmRunning(c, share+"-stopped", 1)(nil); err != nil {
						t.Errorf("after the failed rebuild: %v", err)
					}
				},
				Config: stopFailed.config(),
				Check: resource.ComposeTestCheckFunc(
					dsmProject(c, share+"-stopped", dsmcontainer.StatusBuildFailed, ""),
					dsmRunning(c, share+"-stopped", 0),
					resource.TestCheckNoResourceAttr("synology_container_project.stopped", "built_content_sha256"),
				),
			},
			{
				// Running again: a build, which clears BUILD_FAILED.
				Config: step2.config(),
				Check: resource.ComposeTestCheckFunc(
					dsmProject(c, share+"-stopped", dsmcontainer.StatusRunning, v1),
					dsmRunning(c, share+"-stopped", 1),
				),
			},
			{
				Config: stopPlain.config(),
				Check: resource.ComposeTestCheckFunc(
					dsmProject(c, share+"-stopped", dsmcontainer.StatusStopped, ""),
					dsmRunning(c, share+"-stopped", 0),
					resource.TestCheckResourceAttr("synology_container_project.stopped", "status", "STOPPED"),
				),
			},
		},
	})
}
