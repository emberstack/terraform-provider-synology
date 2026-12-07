resource "synology_time" "this" {
  timezone   = "Athens"
  ntp_server = "pool.ntp.org"
}
