data "synology_firewall" "this" {}

data "synology_firewall_profile" "active" {
  name = data.synology_firewall.this.profile
}

output "global_rules" {
  value = data.synology_firewall_profile.active.adapters["global"].rules
}
