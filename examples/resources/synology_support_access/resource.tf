# The hardening baseline: nothing lets Synology reach this DSM or receive
# data from it.
resource "synology_support_access" "this" {
  remote_support_enabled = false
  fast_support           = false
  device_analytics       = false
}
