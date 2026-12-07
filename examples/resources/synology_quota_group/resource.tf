# DSM applies a group quota to each member of the group.
resource "synology_quota_group" "family_media" {
  group    = synology_group.family.name
  share    = synology_share.media.name
  limit_mb = 51200 # 50 GB
}
