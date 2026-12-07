data "synology_time_zones" "all" {}

output "zone_names" {
  value = data.synology_time_zones.all.zones[*].name
}
