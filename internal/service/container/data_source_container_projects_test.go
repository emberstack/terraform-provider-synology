package container_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func TestContainerProjectsDataSource(t *testing.T) {
	t.Parallel()

	f := containerFake(t)
	f.AddContainerProject("web", "/tfacc-s/web", appV1, "RUNNING", false)
	f.AddContainerProject("agent", "/tfacc-s/agent", appV1, "STOPPED", true)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_container_projects" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.#", "2"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.0.name", "agent"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.0.is_package", "true"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.0.status", "STOPPED"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.1.name", "web"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.1.path", "/tfacc-s/web"),
				resource.TestCheckResourceAttr("data.synology_container_projects.all", "projects.1.real_path", "/volume1/tfacc-s/web"),
				resource.TestCheckResourceAttrSet("data.synology_container_projects.all", "projects.1.id"),
				resource.TestCheckResourceAttrSet("data.synology_container_projects.all", "projects.1.created_at"),
				resource.TestCheckResourceAttrSet("data.synology_container_projects.all", "projects.1.updated_at"),
				resource.TestCheckNoResourceAttr("data.synology_container_projects.all", "projects.1.content"),
			),
		}},
	})
}
