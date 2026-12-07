data "synology_users" "all" {}

output "user_names" {
  value = data.synology_users.all.users[*].name
}
