package container_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// powerConfig triggers action on container name after every change of
// input.
func powerConfig(action, name, input, more string) string {
	return fmt.Sprintf(`
action "synology_container_%[1]s" "this" {
  config {
    name = %[2]q
%[4]s
  }
}

resource "terraform_data" "trigger" {
  input = %[3]q

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_container_%[1]s.this]
    }
  }
}
`, action, name, input, more)
}

func containerState(f *dsmfake.Fake, name string, running bool, started *int, newStart bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		c, ok := f.DockerContainer(name)
		if !ok {
			return fmt.Errorf("no container %s", name)
		}

		if c.Running != running {
			return fmt.Errorf("container %s running = %v, want %v", name, c.Running, running)
		}

		if started != nil {
			if newStart && c.Started == *started {
				return fmt.Errorf("container %s did not start again", name)
			}

			*started = c.Started
		}

		return nil
	}
}

func TestContainerPowerActions(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-app", "alpine:3.20", true, false)

	var started int

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, powerConfig("stop", "tfacc-app", "1", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					containerState(f, "tfacc-app", false, &started, false),
					dockerCalls(f, "SYNO.Docker.Container.stop", 1),
				),
			},
			{
				// Stopping a stopped container sends nothing.
				Config: acctest.FakeConfig(f, powerConfig("stop", "tfacc-app", "2", "")),
				Check:  dockerCalls(f, "SYNO.Docker.Container.stop", 1),
			},
			{
				Config: acctest.FakeConfig(f, powerConfig("start", "tfacc-app", "3", "")),
				Check:  containerState(f, "tfacc-app", true, &started, true),
			},
			{
				// Starting a running container sends nothing.
				Config: acctest.FakeConfig(f, powerConfig("start", "tfacc-app", "4", "")),
				Check:  dockerCalls(f, "SYNO.Docker.Container.start", 1),
			},
			{
				Config: acctest.FakeConfig(f, powerConfig("restart", "tfacc-app", "5", "")),
				Check:  containerState(f, "tfacc-app", true, &started, true),
			},
			{
				Config: acctest.FakeConfig(f, powerConfig("stop", "tfacc-app", "6", "    force = true")),
				Check: resource.ComposeAggregateTestCheckFunc(
					containerState(f, "tfacc-app", false, nil, false),
					dockerCalls(f, "SYNO.Docker.Container.signal", 1),
					dockerCalls(f, "SYNO.Docker.Container.stop", 1),
				),
			},
			{
				// Restarting a stopped container starts it.
				Config: acctest.FakeConfig(f, powerConfig("restart", "tfacc-app", "7", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					containerState(f, "tfacc-app", true, &started, true),
					dockerCalls(f, "SYNO.Docker.Container.restart", 2),
				),
			},
		},
	})
}

func TestContainerPowerRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-app", "alpine:3.20", true, false)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      acctest.FakeConfig(f, powerConfig("stop", "tfacc-none", "1", "")),
				ExpectError: regexp.MustCompile(`DSM lists no container named "tfacc-none"`),
			},
			{
				Config:      acctest.FakeConfig(f, powerConfig("stop", "", "2", "")),
				ExpectError: regexp.MustCompile(`Missing container name`),
			},
			{
				// DSM acknowledges the stop but never applies it.
				PreConfig:   func() { f.IgnoreOnce("SYNO.Docker.Container.stop") },
				Config:      acctest.FakeConfig(f, powerConfig("stop", "tfacc-app", "3", "")),
				ExpectError: regexp.MustCompile(`DSM does not show container "tfacc-app" stopped`),
			},
			{
				// The reply is lost, but the stop took effect: the list
				// decides, and nothing is sent again.
				PreConfig: func() { f.FailAfterOnce("SYNO.Docker.Container.stop", 117) },
				Config:    acctest.FakeConfig(f, powerConfig("stop", "tfacc-app", "4", "")),
				Check: resource.ComposeAggregateTestCheckFunc(
					containerState(f, "tfacc-app", false, nil, false),
					dockerCalls(f, "SYNO.Docker.Container.stop", 2),
				),
			},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Container.start", 1003) },
				Config:      acctest.FakeConfig(f, powerConfig("start", "tfacc-app", "5", "")),
				ExpectError: regexp.MustCompile(`DSM error 1003`),
			},
		},
	})
}

// A container whose process exits at once is stopped again by the time DSM is
// read; its new start time shows the restart.
func TestContainerPowerRestartExits(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("tfacc-app", "alpine:3.20", true, false)

	before, _ := f.DockerContainer("tfacc-app")
	started := before.Started

	f.BeforeDockerCall("SYNO.Docker.Container.restart", func() {
		f.BeforeDockerCall("SYNO.Docker.Container.list", func() { f.SetDockerContainerRunning("tfacc-app", false) })
	})

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, powerConfig("restart", "tfacc-app", "1", "")),
			Check: resource.ComposeAggregateTestCheckFunc(
				containerState(f, "tfacc-app", false, &started, true),
				dockerCalls(f, "SYNO.Docker.Container.restart", 1),
			),
		}},
	})
}

// TestContainerPowerProjectContainer stops a container a compose project
// built; the project then shows the change.
func TestContainerPowerProjectContainer(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddContainerProject("tfacc-web", "/tfacc-s/web", appV1, "RUNNING", false)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, powerConfig("stop", "tfacc-web-app-1", "1", "")),
			Check:  containerState(f, "tfacc-web-app-1", false, nil, false),
		}},
	})
}
