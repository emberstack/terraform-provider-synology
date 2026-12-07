data "synology_container_projects" "all" {}

output "running_projects" {
  value = [for p in data.synology_container_projects.all.projects : p.name if p.status == "RUNNING"]
}
