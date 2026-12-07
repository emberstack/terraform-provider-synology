data "synology_system_services" "all" {}

output "running_services" {
  value = [for s in data.synology_system_services.all.services : s.id if s.active]
}

output "dsm_https_ports" {
  value = one([for p in data.synology_system_services.all.ports : p.destination_ports if p.id == "dms_https"])
}
