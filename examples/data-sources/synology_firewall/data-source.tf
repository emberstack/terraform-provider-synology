data "synology_firewall" "this" {}

output "firewall" {
  value = "${data.synology_firewall.this.enabled ? "on" : "off"}, profile ${data.synology_firewall.this.profile}"
}
