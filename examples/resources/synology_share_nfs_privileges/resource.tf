resource "synology_share_nfs_privileges" "media" {
  share = synology_share.media.name

  # Authoritative and ordered: DSM's NFS rules become exactly these.
  rules = [
    {
      client = "192.0.2.0/24"
      access = "read_write"
    },
    {
      client      = "*.example.com"
      access      = "read_only"
      squash      = "all_to_guest"
      cross_mount = true
    },
  ]
}
