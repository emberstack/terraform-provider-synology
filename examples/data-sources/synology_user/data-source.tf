data "synology_user" "admin" {
  name = "admin"
}

output "admin_disabled" {
  value = data.synology_user.admin.disabled
}
