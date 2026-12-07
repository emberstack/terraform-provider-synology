data "synology_username_policy" "this" {}

output "common_user_names" {
  value = data.synology_username_policy.this.common_names
}
