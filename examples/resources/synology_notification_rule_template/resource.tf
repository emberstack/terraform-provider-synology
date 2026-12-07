resource "synology_notification_rule_template" "storage" {
  name           = "Storage"
  enabled_events = ["VolumeCrashed", "DiskFull"]
}
