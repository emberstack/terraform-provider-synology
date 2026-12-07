data "synology_container_networks" "all" {}

output "macvlan_networks" {
  value = [for n in data.synology_container_networks.all.networks : n.name if n.driver == "macvlan"]
}
