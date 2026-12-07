data "synology_appportal_access_control_profiles" "all" {}

output "profile_ids" {
  value = { for p in data.synology_appportal_access_control_profiles.all.profiles : p.name => p.id }
}
