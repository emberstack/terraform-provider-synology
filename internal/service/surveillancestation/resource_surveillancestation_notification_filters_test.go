package surveillancestation_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	notificationAddr = "synology_surveillancestation_notification_filters.test"
	notificationSet  = "SYNO.SurveillanceStation.Notification.Filter.Set"

	// The types of the events the tests name, and the filter bits.
	evtCameraLost    = 3
	evtCameraResumed = 4
	evtMotion        = 5
	evtPeopleVehicle = 109

	byEmail   = 1
	byPush    = 4
	byWebhook = 32
)

// notificationConfig is the notification filters with the given body lines.
func notificationConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_surveillancestation_notification_filters\" \"test\" {\n"+body+"\n}\n")
}

// filtersAre checks the filters of event types as the fake holds them.
func filtersAre(f *dsmfake.Fake, want map[int64]int64) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for kind, filter := range want {
			if got := f.NotificationFilter(kind); got != filter {
				return fmt.Errorf("the event type %d notifies as %d, want %d", kind, got, filter)
			}
		}

		return nil
	}
}

func TestSurveillanceStationNotificationFilters(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.CheckedEnv(t, f)),
		Steps: []resource.TestStep{
			{
				// The whole set of one way of notifying: the two events named
				// get a push, the one that had one by default loses it, and the
				// other ways stay as they were.
				Config: notificationConfig(f, `  push_events = ["camera_connect_lost", "camera_connect_resumed"]`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(notificationAddr, "id", "notification_filters"),
					resource.TestCheckResourceAttr(notificationAddr, "push_events.#", "2"),
					resource.TestCheckResourceAttrSet(notificationAddr, "email_events.#"),
					resource.TestCheckResourceAttr(notificationAddr, "sms_events.#", "0"),
					filtersAre(f, map[int64]int64{
						evtCameraLost: byEmail | byPush, evtCameraResumed: byEmail | byPush, evtMotion: byEmail,
						evtPeopleVehicle: byEmail | byWebhook,
					}),
				),
			},
			{
				ResourceName:      notificationAddr,
				ImportState:       true,
				ImportStateId:     "notification_filters",
				ImportStateVerify: true,
			},
			{
				// Two ways at once; a set that is empty turns its way off for
				// every event.
				Config: notificationConfig(f, `  push_events    = ["camera_connect_lost"]
  webhook_events = []
  email_events   = ["camera_connect_lost", "motion_detection"]
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(notificationAddr, "email_events.#", "2"),
					resource.TestCheckResourceAttr(notificationAddr, "webhook_events.#", "0"),
					filtersAre(f, map[int64]int64{evtCameraLost: byEmail | byPush, evtCameraResumed: 0, evtMotion: byEmail, evtPeopleVehicle: 0}),
				),
			},
			{
				// A change on Surveillance Station's page is put back.
				PreConfig: func() { f.SetNotificationFilter(evtCameraResumed, byPush) },
				Config: notificationConfig(f, `  push_events    = ["camera_connect_lost"]
  webhook_events = []
  email_events   = ["camera_connect_lost", "motion_detection"]
`),
				Check: filtersAre(f, map[int64]int64{evtCameraResumed: 0}),
			},
		},
	})

	// Destroying leaves the filters as they are.
	if got := f.NotificationFilter(evtCameraLost); got != byEmail|byPush {
		t.Errorf("after destroy the event type %d notifies as %d, want %d", evtCameraLost, got, byEmail|byPush)
	}
}

func TestSurveillanceStationNotificationFiltersRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	for _, tc := range []struct {
		name, body, want string
	}{
		{"unknown event", `  push_events = ["camera_connect_lost", "earthquake"]`, "has no event named earthquake"},
		// An event of an add-on the fake does not run.
		{"unlisted event", `  push_events = ["vs_added"]`, "does not list the event vs_added here"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      notificationConfig(f, tc.body),
					ExpectError: wrapped(tc.want),
				}},
			})

			if n := f.Calls(notificationSet); n != 0 {
				t.Errorf("%d writes of a refused configuration", n)
			}
		})
	}
}
