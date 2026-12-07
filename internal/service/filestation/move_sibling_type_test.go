package filestation_test

import (
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The object /a/x is renamed to /a/y outside Terraform, and /a also holds an
// entry of the other type created in the object's second. A plan made
// without a refresh moves the object to /b/y. Under a name that is not its
// own, the object binds only when nothing else in its folder was created in
// that second, whatever its type: the move is refused, and nothing is moved.
func TestFileStationMoveSiblingOfTheOtherTypeStillCrowds(t *testing.T) {
	t.Parallel()

	kinds := boundByTimeKinds()

	for i, k := range kinds {
		other := kinds[1-i]

		t.Run(k.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, renamed, sibling, to := "/tfacc-s/a/"+k.x, "/tfacc-s/a/"+k.y, "/tfacc-s/a/sibling", "/tfacc-s/b/"+k.y

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						other.stranger(f, sibling)
						sameSecond(f, from, sibling)

						return nil
					}},
					{
						PreConfig:   func() { f.MovePath(from, renamed) },
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(`(?s)Cannot tell the moved .* apart.*holds\s+more\s+than\s+one\s+entry\s+created\s+in\s+the\s+same\s+second`),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							k.holds(f, renamed, "mine"),
							other.holds(f, sibling, "other"),
							pathGone(f, to),
						),
					},
				},
			})
		})
	}
}
