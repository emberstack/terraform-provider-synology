resource "synology_appportal_access_control_profile" "office" {
  name = "office"

  # Applied top to bottom: the office network and one VPN address, then
  # nobody else.
  rules = [
    { address = "192.0.2.0/24", allow = true },
    { address = "2001:db8::10", allow = true },
    { allow = false },
  ]
}
