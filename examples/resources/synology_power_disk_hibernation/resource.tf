resource "synology_power_disk_hibernation" "this" {
  internal_idle_minutes = 20
  usb_idle_minutes      = 30
  log_enabled           = true
}
