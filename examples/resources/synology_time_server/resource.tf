# Serve time to other devices on the network over NTP.
resource "synology_time_server" "this" {
  enabled = true
}
