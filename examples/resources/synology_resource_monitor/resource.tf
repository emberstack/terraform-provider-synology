# Keep the history of resource usage, so Resource Monitor can show past days.
resource "synology_resource_monitor" "this" {
  history_enabled = true
}
