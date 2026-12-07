data "synology_appportal_applications" "all" {}

output "applications" {
  value = { for a in data.synology_appportal_applications.all.applications : a.display_name => a.id }
}
