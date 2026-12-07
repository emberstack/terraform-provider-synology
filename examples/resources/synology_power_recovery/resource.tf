# Start DSM again by itself when power returns after a failure.
resource "synology_power_recovery" "this" {
  restore_power = true
}
