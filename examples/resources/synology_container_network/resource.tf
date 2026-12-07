# A bridge network in a fixed subnet, for compose projects to share.
resource "synology_container_network" "backend" {
  name     = "backend"
  subnet   = "198.51.100.0/24"
  gateway  = "198.51.100.1"
  ip_range = "198.51.100.128/25"
}

# A project joins it as an external network. Referring to the network's
# name creates the network first and deletes it last.
resource "synology_container_project" "api" {
  name = "api"
  path = synology_filestation_folder.api.path
  spec = {
    services = {
      api = {
        image    = "nginx:1.27"
        networks = ["backend"]
      }
    }
    networks = {
      backend = {
        external = true
        name     = synology_container_network.backend.name
      }
    }
  }
}

# A network whose members Terraform manages: the provider connects and
# disconnects containers to match the list. Docker picks the subnet.
resource "synology_container_network" "monitoring" {
  name       = "monitoring"
  containers = ["api-api-1"]

  depends_on = [synology_container_project.api]
}
