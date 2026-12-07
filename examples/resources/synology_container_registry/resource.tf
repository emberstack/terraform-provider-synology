variable "registry_password" {
  type      = string
  ephemeral = true
}

# A private registry. The password is write-only: change
# password_wo_version to send a new one.
resource "synology_container_registry" "private" {
  name                = "private"
  url                 = "https://registry.example.com"
  username            = "deploy"
  password_wo         = var.registry_password
  password_wo_version = 1
}
