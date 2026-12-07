data "synology_firewall_geoip_countries" "all" {}

output "geoip_country_count" {
  value = length(data.synology_firewall_geoip_countries.all.codes)
}
