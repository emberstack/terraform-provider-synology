# The compose file verbatim. Anything compose accepts can be written, such as
# a macvlan network that gives a container its own address on the LAN.
resource "synology_container_project" "dns" {
  name    = "dns"
  path    = synology_filestation_folder.dns.path
  content = <<-EOT
    services:
      dns:
        image: alpine:3.20
        command: ["sleep", "infinity"]
        networks:
          lan:
            ipv4_address: 192.0.2.10
    networks:
      lan:
        driver: macvlan
        driver_opts:
          parent: eth0
        ipam:
          config:
            - subnet: 192.0.2.0/24
              gateway: 192.0.2.1
  EOT
}

# The compose file as an object, rendered to YAML with sorted keys. A build
# that pulls large images may need more than the default 30 minutes.
resource "synology_container_project" "web" {
  name = "web"
  path = synology_filestation_folder.web.path
  spec = {
    services = {
      web = {
        image   = "nginx:1.27"
        ports   = ["8080:80"]
        restart = "unless-stopped"
      }
    }
  }

  timeouts {
    create = "60m"
    update = "60m"
  }
}

# An existing compose file, here one Terraform manages as a file. The
# provider never writes it; a hash of its content in rebuild_triggers
# rebuilds the project in the same apply that changes the file.
resource "synology_filestation_file" "app_compose" {
  path    = "${synology_filestation_folder.app.path}/compose.yaml"
  content = file("${path.module}/compose.yaml")
}

resource "synology_container_project" "app" {
  name             = "app"
  compose_file     = synology_filestation_file.app_compose.path
  rebuild_triggers = { compose = sha256(synology_filestation_file.app_compose.content) }
}

# Created, but not built or started.
resource "synology_container_project" "standby" {
  name    = "standby"
  path    = synology_filestation_folder.standby.path
  content = file("${path.module}/standby.yaml")
  running = false
}
