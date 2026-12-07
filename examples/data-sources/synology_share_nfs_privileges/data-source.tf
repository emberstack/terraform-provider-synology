data "synology_share_nfs_privileges" "media" {
  share = "media"
}

output "nfs_clients" {
  value = data.synology_share_nfs_privileges.media.rules[*].client
}
