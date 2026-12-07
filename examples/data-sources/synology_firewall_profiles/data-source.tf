data "synology_firewall_profiles" "all" {}

output "firewall_profiles" {
  value = data.synology_firewall_profiles.all.names
}
