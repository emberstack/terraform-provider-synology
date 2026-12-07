data "synology_ddns_interfaces" "all" {}

output "interface_addresses" {
  value = { for i in data.synology_ddns_interfaces.all.interfaces : i.name => i.ipv4 }
}
