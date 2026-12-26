package container_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// TestAccContainerActions stops, starts, restarts and force-stops the
// container of a project the test builds with its own client, through
// actions triggered by a terraform_data resource. The project is not a
// resource here, so its own plan never starts the container again.
func TestAccContainerActions(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.Shares)
	ctx := context.Background()

	share := acctest.Prefix + token + "-ca"
	project := share + "-app"
	app := project + "-app-1"

	if err := dsmshare.Create(ctx, c, share, dsmshare.Settings{Volume: acctest.ShareVolume(t, c)}); err != nil {
		t.Fatal(err)
	}

	if err := dsmfilestation.CreateFolder(ctx, c, "/"+share+"/app", false); err != nil {
		t.Fatal(err)
	}

	p, err := dsmcontainer.Create(ctx, c, project, "/"+share+"/app", appV1)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := dsmcontainer.Build(ctx, c, p.ID); err != nil {
		t.Fatal(err)
	}

	trigger := func(action, input, more string) string {
		return acctest.LiveConfig(fmt.Sprintf(`
action "synology_container_%[1]s" "this" {
  config {
    name = %[4]q
%[3]s
  }
}

resource "terraform_data" "trigger" {
  input = %[2]q

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_container_%[1]s.this]
    }
  }
}
`, action, input, more, app))
	}

	var startedAt string

	state := func(running, newStart bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			x, found, err := dsmcontainer.FindContainer(ctx, c, app)
			if err != nil || !found {
				return fmt.Errorf("container %s: found %v, %v", app, found, err)
			}

			if x.Running != running {
				return fmt.Errorf("container %s running = %v, want %v", app, x.Running, running)
			}

			if newStart && x.StartedAt == startedAt {
				return fmt.Errorf("container %s did not start again (started %s)", app, x.StartedAt)
			}

			startedAt = x.StartedAt

			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: trigger("stop", "1", ""), Check: state(false, false)},
			{Config: trigger("stop", "2", ""), Check: state(false, false)},
			{Config: trigger("start", "3", ""), Check: state(true, true)},
			{Config: trigger("restart", "4", ""), Check: state(true, true)},
			{Config: trigger("stop", "5", "    force = true"), Check: state(false, false)},
		},
	})
}
