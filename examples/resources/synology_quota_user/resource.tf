resource "synology_quota_user" "alice_media" {
  user     = synology_user.alice.name
  share    = synology_share.media.name
  limit_mb = 102400 # 100 GB
}
