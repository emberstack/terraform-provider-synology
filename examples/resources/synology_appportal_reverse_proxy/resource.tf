# Serve a container on https://app.example.com through DSM's web server,
# only to clients on the office network.
resource "synology_appportal_access_control_profile" "office" {
  name = "office"
  rules = [
    { address = "192.0.2.0/24", allow = true },
    { allow = false },
  ]
}

resource "synology_appportal_reverse_proxy" "app" {
  description = "app"

  source = {
    protocol = "https"
    hostname = "app.example.com"
    port     = 443
  }

  destination = {
    protocol = "http"
    hostname = "localhost"
    port     = 8080
  }

  hsts                      = true
  access_control_profile_id = synology_appportal_access_control_profile.office.id

  # WebSocket support.
  custom_headers = [
    { name = "Upgrade", value = "$http_upgrade" },
    { name = "Connection", value = "$connection_upgrade" },
  ]
}
