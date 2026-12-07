data "synology_ddns_external_ip" "this" {}

output "wan_ipv4" {
  value = one([for a in data.synology_ddns_external_ip.this.addresses : a.ipv4 if a.type == "WAN"])
}
