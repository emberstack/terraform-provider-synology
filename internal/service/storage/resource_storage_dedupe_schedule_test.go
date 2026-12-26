package storage_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const dedupeRes = "synology_storage_dedupe_schedule.test"

func TestStorageDedupeSchedule(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(body string) string {
		return acctest.FakeConfig(f, "resource \"synology_storage_dedupe_schedule\" \"test\" {\n"+body+"}\n")
	}

	want := plan(map[int][]int{0: {1, 2}, 3: {4}})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy: func(*terraform.State) error {
			if got := f.DedupePlan(); got != want {
				return fmt.Errorf("destroy changed DSM's plan")
			}

			return nil
		},
		Steps: []resource.TestStep{
			{
				// Unset: DSM's default shows, nothing is written.
				Config: config(""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(dedupeRes, "id", "dedupe"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.%", "7"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.sunday.#", "24"),
					resource.TestCheckResourceAttr(dedupeRes, "run_window.monday.#", "11"),
					resource.TestCheckTypeSetElemAttr(dedupeRes, "run_window.monday.*", "6"),
					resource.TestCheckTypeSetElemAttr(dedupeRes, "run_window.monday.*", "20"),
				),
			},
			{
				Config: config("  run_window = {\n    sunday    = [2, 1]\n    wednesday = [4]\n  }\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(dedupeRes, "run_window.%", "2"),
					func(*terraform.State) error {
						if got := f.DedupePlan(); got != want {
							return fmt.Errorf("DSM holds %s", got)
						}

						return nil
					},
				),
			},
			{
				// A change made in DSM shows as a diff.
				PreConfig: func() { f.SetDedupePlan(strings.Repeat("1", 168)) },
				Config:    config("  run_window = {\n    sunday    = [2, 1]\n    wednesday = [4]\n  }\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(dedupeRes, plancheck.ResourceActionUpdate)},
				},
			},
			{
				ResourceName:      dedupeRes,
				ImportState:       true,
				ImportStateId:     "dedupe",
				ImportStateVerify: true,
			},
			{
				ResourceName:    dedupeRes,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})

	if n := f.Calls("SYNO.Storage.CGI.BtrfsDedupe.set_schedule_plan"); n != 2 {
		t.Errorf("%d writes, want 2", n)
	}
}

func TestStorageDedupeScheduleInvalid(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PlanOnly:    true,
			Config:      acctest.FakeConfig(f, "resource \"synology_storage_dedupe_schedule\" \"test\" {\n  run_window = { Sunday = [1] }\n}\n"),
			ExpectError: regexp.MustCompile(`Unknown day`),
		}},
	})
}

// An hour of the run window may be unknown until the apply.
func TestStorageDedupeScheduleUnknownHour(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	config := func(hours string) string {
		return acctest.FakeConfig(f, "resource \"synology_storage_dedupe_schedule\" \"test\" {\n  run_window = { sunday = "+hours+" }\n}\n"+
			"resource \"terraform_data\" \"hour\" {\n  input = 3\n}\n")
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("[terraform_data.hour.output, 24]"), ExpectError: regexp.MustCompile(`Hour 24 is not between`)},
			{
				Config: config("[terraform_data.hour.output]"),
				Check:  resource.TestCheckTypeSetElemAttr(dedupeRes, "run_window.sunday.*", "3"),
			},
		},
	})
}
