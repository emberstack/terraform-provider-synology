# Pull an image ahead of the projects that use it.
resource "synology_container_image" "nginx" {
  repository = "nginx"
  tag        = "1.27"
}

# A moving tag, pulled again whenever the trigger changes.
resource "synology_container_image" "app" {
  repository    = "ghcr.io/example/app"
  tag           = "stable"
  pull_triggers = { release = "2026-12" }

  timeouts {
    create = "1h"
    update = "1h"
  }
}
