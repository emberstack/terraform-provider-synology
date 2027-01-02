package surveillancestation

import (
	"context"
	"slices"
	"strconv"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// NotificationChannels maps the names of the ways Surveillance Station
// notifies to the bits of an event's filter; NotificationChannelNames lists
// them in the order of its Rules page.
var (
	NotificationChannels     = map[string]int64{"email": 1 << 0, "sms": 1 << 1, "push": 1 << 2, "webhook": 1 << 5}
	NotificationChannelNames = []string{"email", "sms", "push", "webhook"}
)

// notificationEvents are the events Surveillance Station can notify of, as its
// own page names them, in lower case: an event's type is its place in the
// list, from 1. An install lists only the events of what it runs.
var notificationEvents = []string{
	"add_camera", "delete_camera", "camera_connect_lost", "camera_connect_resumed", "motion_detection", "cam_app_vmd_triggered",
	"cam_di_triggered", "cam_ext_di_triggered", "motiondetected_alarmtriggered", "cam_audio_detected", "cam_tampering_detected",
	"cam_pir_detected", "cam_app_triggered", "rotation_limit_reached", "stop_rec_limit_reached", "vs_added", "vs_deleted", "vs_connect_lost",
	"vs_connect_resumed", "slave_ds_added", "slave_ds_deleted", "slave_ds_connect_lost", "slave_ds_connect_resumed", "failover_started",
	"failover_recover_started", "failover_recover_stopped", "failover_finished", "device_added", "device_deleted", "device_conn_lost",
	"device_conn_resumed", "camera_recording_failed", "rec_storage_removed", "rec_storage_installed", "ext_device_01", "ext_device_02",
	"ext_device_03", "ext_device_04", "ext_device_05", "ext_device_06", "ext_device_07", "ext_device_08", "ext_device_09", "ext_device_10",
	"snapshot_limit_reached", "door_conn_lost", "door_conn_resumed", "door_access_granted", "door_access_denied", "door_alarm_detected",
	"door_tampering_detected", "acs_ctrler_alarm_logged", "acs_ctrler_casing_open", "vs_fan_failed", "vs_overheat", "iomodule_di_triggered",
	"iomodule_conn_lost", "iomodule_conn_resumed", "home_mode_enter", "home_mode_leave", "dva_event_detection", "intercom_doorbell",
	"intercom_access", "intercom_rex", "intercom_lock", "intercom_unlock", "pos_new_transaction", "pos_user_1", "pos_user_2", "pos_user_3",
	"pos_user_4", "pos_user_5", "archive_daily_report", "archive_server_disconn", "archive_server_resume", "archive_rotate_file",
	"archive_no_space", "archive_task_complete", "ss_archive_stop_rec_limit_reached", "ipspeaker_connect_lost", "ipspeaker_connect_resumed",
	"client_conn_lost", "client_logout", "ss_archiving_task_too_slow", "dva_rule_triggered", "dva_people_reach_limit",
	"dva_rotate_detection_result", "dva_no_space", "dva_tampering", "action_rule", "face_blocked_list_detected", "face_allowed_list_detected",
	"face_vip_list_detected", "face_recognized_face_detected", "face_unidentified_face_detected", "face_rotate_detection_results",
	"face_no_space", "dva_too_many_people_in_region", "dva_unknown_license_plate", "dva_allowed_license_plate", "dva_blocked_license_plate",
	"bookmark_limit_reached", "ss_dual_rec_failed", "ss_dual_rec_rotation_limit_reached", "dva_car_reach_limit", "ss_c2_connect_failed",
	"ss_c2_connect_resumed", "ss_c2_rec_rotation_limit_reached", "cam_people_vehicle_detected", "cam_too_many_people_in_region",
	"cam_intrusion_detected", "camerad_stopped_abnormally", "cam_low_fps", "cam_back_to_uncrowd", "cam_qrcode_detected", "cam_sdcard_unmount",
	"cam_sdcard_mount", "cam_sdcard_critical", "cam_unknown_license_plate_detected", "cam_allowed_license_plate_detected",
	"cam_blocked_license_plate_detected", "cam_smoke_detected", "cam_vacancy_detected", "cam_loitering_detected", "cam_face_detected",
	"cam_face_temperature", "cam_temperature", "cam_high_temperature", "cam_low_temperature", "cam_unattended_object", "cam_missing_object",
	"cam_tailgating_detected", "cam_running_detected", "cam_object_detected", "cam_enter_detected", "cam_exit_detected", "switch_conn_lost",
	"switch_conn_recovered", "switch_power_budget_exceeded", "switch_power_usage_recovered",
}

// NotificationEventNames lists every event the provider has a name for.
var NotificationEventNames = slices.Clone(notificationEvents)

// NotificationEventType returns Surveillance Station's type of the event
// named, or false.
func NotificationEventType(name string) (int64, bool) {
	i := slices.Index(notificationEvents, name)

	return int64(i + 1), i >= 0
}

// NotificationFilter is how Surveillance Station notifies of one event.
type NotificationFilter struct {
	// Type is Surveillance Station's number of the event, and Event its name,
	// empty for a type the provider has no name for.
	Type  int64
	Event string
	// Channels holds a bit of NotificationChannels for every way Surveillance
	// Station notifies of the event.
	Channels int64
}

// NotificationFilters returns the filter of every event this Surveillance
// Station lists, sorted by type.
func NotificationFilters(ctx context.Context, c *client.Client) ([]NotificationFilter, error) {
	m := MethodNotificationFilterGet

	var data struct {
		List []dsm.Object `json:"list"`
	}

	if err := c.Call(ctx, m, client.Params{}, &data); err != nil {
		return nil, err
	}

	out := make([]NotificationFilter, 0, len(data.List))

	for _, o := range data.List {
		kind, channels := o.Int("eventType"), o.Int("filter")
		if kind == nil || channels == nil {
			return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "an event lacks its eventType or filter"}
		}

		f := NotificationFilter{Type: *kind, Channels: *channels}
		if *kind >= 1 && *kind <= int64(len(notificationEvents)) {
			f.Event = notificationEvents[*kind-1]
		}

		out = append(out, f)
	}

	slices.SortFunc(out, func(a, b NotificationFilter) int { return int(a.Type - b.Type) })

	return out, nil
}

// SetNotificationFilters writes the filters of the event types given, and
// leaves every other event as it is. Surveillance Station takes any type and
// any bits, and ignores a type it does not list.
func SetNotificationFilters(ctx context.Context, c *client.Client, filters map[int64]int64) error {
	p := client.Params{}
	for kind, channels := range filters {
		p[strconv.FormatInt(kind, 10)] = channels
	}

	return c.Call(ctx, MethodNotificationFilterSet, p, nil)
}
