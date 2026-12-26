package storage_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const reclaimRes = "synology_storage_space_reclamation_schedule.test"

func TestStorageSpaceReclamationSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n"+body+"}\n")
	}

	want := plan(map[int][]int{6: {1, 2}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if p, o := f.Reclaim(); p != want || o != "run_setting_time" {
				return fmt.Errorf("destroy changed DSM's schedule")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				// Unset: DSM's default, any time, shows; nothing is written.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(reclaimRes, "id", "space-reclamation"),
					resource.TestCheckResourceAttr(reclaimRes, "limit_run_time", "false"),
					resource.TestCheckResourceAttr(reclaimRes, "run_window.%", "7"),
				),
			},
			{
				Config: config("  limit_run_time = true\n  run_window = { saturday = [1, 2] }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(reclaimRes, "limit_run_time", "true"),
					resource.TestCheckResourceAttr(reclaimRes, "run_window.%", "1"),
					func(*terraform.State) error {
						if p, o := f.Reclaim(); p != want || o != "run_setting_time" {
							return fmt.Errorf("DSM holds %s, %s", p, o)
						}

						return nil
					},
				),
			},
			{
				// A change made in DSM to a managed setting shows
				// as a diff and is put back.
				PreConfig: func() { f.SetReclaim(want, "run_all_time") },
				Config:    config("  limit_run_time = true\n  run_window = { saturday = [1, 2] }\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(reclaimRes, plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:      reclaimRes,
				ImportState:       true,
				ImportStateId:     "space-reclamation",
				ImportStateVerify: true,
			},
			{
				ResourceName:    reclaimRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	if n := f.Calls("SYNO.Storage.CGI.Storage.set_space_reclaim_schedule"); n != 2 {
		t.Errorf("%d writes, want 2", n)
	}
}

// DSM takes a window without an hour, which then never lets reclamation run.
func TestStorageSpaceReclamationScheduleEmptyWindow(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = true\n  run_window = {}\n}\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(reclaimRes, "limit_run_time", "true"),
				resource.TestCheckResourceAttr(reclaimRes, "run_window.%", "0"),
				func(*terraform.State) error {
					if p, o := f.Reclaim(); p != plan(nil) || o != "run_setting_time" {
						return fmt.Errorf("DSM holds %s, %s", p, o)
					}

					return nil
				},
			),
		}},
	})
}

func TestStorageSpaceReclamationScheduleWriteIgnored(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.IgnoreOnce("SYNO.Storage.CGI.Storage.set_space_reclaim_schedule")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, "resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = true\n}\n"),
			ExpectError: regexp.MustCompile(`(?s)DSM.+accepted.+the.+change,.+but.+did.+not.+show.+it`),
		}},
	})
}

// A change DSM shows between the plan and the apply of another setting is read
// back, not rejected.
func TestStorageSpaceReclamationUnmanagedChangeDuringApply(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	cfg := func(limit bool) string {
		return acctest.FakeConfig(f, fmt.Sprintf("resource \"synology_storage_space_reclamation_schedule\" \"test\" {\n  limit_run_time = %t\n}\n", limit))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: cfg(false)},
			{
				Config: cfg(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{acctest.BetweenPlanAndApply(func() { f.SetReclaim(plan(map[int][]int{6: {3}}), "run_all_time") })},
				},
				Check: resource.TestCheckResourceAttr("synology_storage_space_reclamation_schedule.test", "run_window.%", "1"),
			},
			{
				Config: cfg(true),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}
