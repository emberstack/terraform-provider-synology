data "synology_group" "administrators" {
  name = "administrators"
}

output "administrators" {
  value = data.synology_group.administrators.members
}
