data "synology_firewall_adapters" "all" {}

output "firewall_adapters" {
  value = data.synology_firewall_adapters.all.names
}
