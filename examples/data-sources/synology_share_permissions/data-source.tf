data "synology_share_permissions" "media" {
  share = "media"
}

output "who_can_write" {
  value = [for u in data.synology_share_permissions.media.users : u.name if u.effective == "read_write"]
}
