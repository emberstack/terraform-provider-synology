data "synology_share" "media" {
  name = "media"
}

output "media_quota_used_mb" {
  value = data.synology_share.media.quota_used_mb
}
