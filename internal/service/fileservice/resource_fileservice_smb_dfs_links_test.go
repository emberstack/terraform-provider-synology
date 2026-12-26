package fileservice_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A reply without the list reads as null, so a refresh goes on, but the list
// is not written while DSM does not show it: the write would remove links
// nobody has seen.
func TestFileServiceSMBDFSLinksWithoutList(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const typ = "synology_fileservice_smb_dfs_links"

	links := func(name string) string {
		return config(f, typ, `  links = [{ folder = "/tfacc-dfs", name = "`+name+`", server = "nas.example.com", share = "tfacc", enabled = true }]`)
	}

	stored := func(name string) []any {
		return []any{map[string]any{"enabled": true, "link_name": name, "link_to": "/tfacc-dfs", "source_folder": dfsTarget + "tfacc"}}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: links("tfacc-a"), Check: holds(f, apiMSDFS, "rules", stored("tfacc-a"))},
			{
				PreConfig: func() { f.SetFileServiceSetting(apiMSDFS, "rules", nil) },
				Config:    links("tfacc-b"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{priorNull{typ + ".test", "links"}},
				},
				ExpectError: regexp.MustCompile(`does\s+not\s+hold\s+its\s+SMB\s+DFS\s+links`),
			},
			{
				// With the links left to DSM there is nothing to write.
				Config: config(f, typ, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: calls(f, apiMSDFS+".set", 1),
			},
			{
				// DSM shows the list again, and the plan the replacement.
				PreConfig: func() { f.SetFileServiceSetting(apiMSDFS, "rules", stored("tfacc-a")) },
				Config:    links("tfacc-b"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiMSDFS, "rules", stored("tfacc-b")),
					calls(f, apiMSDFS+".set", 2),
				),
			},
		},
	})
}
