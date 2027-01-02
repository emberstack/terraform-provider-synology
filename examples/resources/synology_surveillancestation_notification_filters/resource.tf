# A push notification when a camera drops off or comes back, and for motion;
# no event sends an SMS. E-mail and webhooks stay as Surveillance Station has
# them.
resource "synology_surveillancestation_notification_filters" "this" {
  push_events = [
    "camera_connect_lost",
    "camera_connect_resumed",
    "motion_detection",
  ]

  sms_events = []
}
