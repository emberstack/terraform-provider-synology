package surveillancestation

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// notificationSetting is the attribute that lists the events of a channel.
func notificationSetting(channel string) string {
	return channel + "_events"
}

// NewSurveillanceStationNotificationFiltersResource returns the
// synology_surveillancestation_notification_filters resource.
func NewSurveillanceStationNotificationFiltersResource() resource.Resource {
	by := map[string]string{
		"email":   "an e-mail",
		"sms":     "an SMS",
		"push":    "a push notification to Surveillance Station's mobile applications",
		"webhook": "a webhook",
	}

	settings := make([]settingsgroup.Setting, 0, len(by))
	for _, channel := range dsmsurveillancestation.NotificationChannelNames {
		settings = append(settings, settingsgroup.Setting{
			Name: notificationSetting(channel), Kind: settingsgroup.StringSet,
			Description: "Every event Surveillance Station sends " + by[channel] + " for. An event left out of the set sends none.",
		})
	}

	return settingsgroup.New(settingsgroup.Def{
		TypeName: "surveillancestation_notification_filters",
		Group:    "notification_filters",
		Kind:     "Surveillance Station notification filters",
		Description: "How Surveillance Station notifies of each event (Notification > Rules): by e-mail, SMS, a push to its mobile " +
			"applications, or a webhook. Each setting is the whole set of events of one way of notifying. Surveillance Station lists " +
			"only the events of what it runs: naming one it does not list is refused. The services that deliver a notification, " +
			"such as the mail server, and the rules of a single camera are not managed. Events are named as Surveillance " +
			"Station's own page names them, in lower case: `" + strings.Join(dsmsurveillancestation.NotificationEventNames, "`, `") + "`.",
		Settings:  settings,
		Lock:      "surveillancestation-notification-filters",
		Read:      readNotificationFilters,
		Validate:  validateNotificationEvents,
		Preflight: checkNotificationEvents,
		Send:      sendNotificationFilters,
	})
}

// readNotificationFilters reads, for each way of notifying, the events that
// use it, and keeps the filters themselves for the write.
func readNotificationFilters(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
	filters, err := dsmsurveillancestation.NotificationFilters(ctx, c)
	if err != nil {
		return nil, err
	}

	v := settingsgroup.Values{}

	for channel, bit := range dsmsurveillancestation.NotificationChannels {
		events := []string{}

		for _, f := range filters {
			if f.Event != "" && f.Channels&bit != 0 {
				events = append(events, f.Event)
			}
		}

		slices.Sort(events)
		v[notificationSetting(channel)] = events
	}

	settingsgroup.SetSnapshot(v, filters)

	return v, nil
}

// validateNotificationEvents refuses a name no event has.
func validateNotificationEvents(want settingsgroup.Values, diags *diag.Diagnostics) {
	for _, channel := range dsmsurveillancestation.NotificationChannelNames {
		events, _ := want[notificationSetting(channel)].([]string)

		for _, event := range events {
			if _, known := dsmsurveillancestation.NotificationEventType(event); !known {
				diags.AddAttributeError(path.Root(notificationSetting(channel)), "Invalid event",
					"Surveillance Station has no event named "+strings.ReplaceAll(event, "`", "")+". The resource's description lists the names.")
			}
		}
	}
}

// checkNotificationEvents refuses an event this Surveillance Station does not
// list: it ignores a filter of one, so the apply would never show it.
func checkNotificationEvents(_ context.Context, _ *client.Client, current, changed settingsgroup.Values) error {
	listed := map[string]bool{}
	for _, f := range settingsgroup.SnapshotOf[[]dsmsurveillancestation.NotificationFilter](current) {
		listed[f.Event] = true
	}

	for _, channel := range dsmsurveillancestation.NotificationChannelNames {
		events, _ := changed[notificationSetting(channel)].([]string)

		for _, event := range events {
			if !listed[event] {
				return kit.Problemf("Surveillance Station does not list the event %s here, so it cannot notify of it: it lists only "+
					"the events of what it runs, such as its add-ons. Remove it from %s.", event, notificationSetting(channel))
			}
		}
	}

	return nil
}

// sendNotificationFilters writes the filters of the events the changed sets
// change, and leaves the others: each keeps the bits of the ways the
// configuration does not manage.
func sendNotificationFilters(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	filters := map[int64]int64{}

	for _, f := range settingsgroup.SnapshotOf[[]dsmsurveillancestation.NotificationFilter](current) {
		if f.Event == "" {
			continue
		}

		channels := f.Channels

		for channel, bit := range dsmsurveillancestation.NotificationChannels {
			events, managed := changed[notificationSetting(channel)].([]string)

			switch {
			case !managed:
			case slices.Contains(events, f.Event):
				channels |= bit
			default:
				channels &^= bit
			}
		}

		if channels != f.Channels {
			filters[f.Type] = channels
		}
	}

	if len(filters) == 0 {
		return nil
	}

	return dsmsurveillancestation.SetNotificationFilters(ctx, c, filters)
}
