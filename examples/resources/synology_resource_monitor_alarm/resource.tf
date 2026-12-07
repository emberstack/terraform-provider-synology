# Notify when the CPU stays above 90 %.
resource "synology_resource_monitor_alarm" "cpu" {
  metric    = "cpu"
  threshold = 90
}
