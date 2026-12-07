data "synology_container_registries" "all" {}

output "active_registry" {
  value = data.synology_container_registries.all.active
}
