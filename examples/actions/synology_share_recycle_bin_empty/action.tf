action "synology_share_recycle_bin_empty" "media" {
  config {
    share = "media"
  }
}

# Run it with: terraform apply -invoke=action.synology_share_recycle_bin_empty.media
