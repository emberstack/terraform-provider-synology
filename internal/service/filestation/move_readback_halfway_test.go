package filestation_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// The folder /a/x is moved to /b/x outside Terraform (as a parent folder's
// move would), and a plan made without a refresh moves it to /b/y. It is
// found half way, at /b/x, and renamed from there in one step, which does
// nothing (its reply lost, or acknowledged and not applied). Right before the
// step, someone takes /b/y with a folder of another second. The folder never
// left where the step began, so the move is not done and the stranger at
// /b/y is never taken for it: state follows the folder to /b/x.
func TestFileStationMoveReadBackHalfWayNeverTakesAStranger(t *testing.T) {
	t.Parallel()

	k := boundByTimeKinds()[0]

	for _, c := range []struct {
		name   string
		ignore bool
		err    string
	}{
		{"reply lost", false, "The move did not complete"},
		{"acknowledged, not applied", true, "DSM accepted the move, but did not show it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFolder("/tfacc-s/a")
			f.AddFolder("/tfacc-s/b")

			from, halfWay, to := "/tfacc-s/a/x", "/tfacc-s/b/x", "/tfacc-s/b/y"

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: k.config(f, from), Check: func(*terraform.State) error {
						k.fill(f, from)
						return nil
					}},
					{
						PreConfig: func() {
							f.MovePath(from, halfWay)
							f.AfterOnce("SYNO.FileStation.Mount.List.get", func() { k.stranger(f, to) })

							if c.ignore {
								f.IgnoreOnce("SYNO.FileStation.Rename.rename")
							} else {
								f.FailOnce("SYNO.FileStation.Rename.rename", 100)
							}
						},
						Config:      k.config(f, to),
						ExpectError: regexp.MustCompile(fmt.Sprintf(`(?s)%s.*State\s+holds\s+%q`, regexp.QuoteMeta(c.err), halfWay)),
					},
					{
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(k.address(), "path", halfWay),
							k.holds(f, halfWay, "mine"),
							k.holds(f, to, "other"),
						),
					},
				},
				CheckDestroy: k.holds(f, to, "other"),
			})
		})
	}
}
