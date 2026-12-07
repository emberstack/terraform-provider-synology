data "synology_share_snapshots" "media" {
  share = "media"
}

output "latest_snapshot" {
  value = try(data.synology_share_snapshots.media.snapshots[0].name, null)
}
