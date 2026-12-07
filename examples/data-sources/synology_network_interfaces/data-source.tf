data "synology_network_interfaces" "all" {}

output "connected_addresses" {
  value = {
    for i in data.synology_network_interfaces.all.interfaces : i.name => i.ipv4
    if i.status == "connected"
  }
}
