resource "synology_fileservice_ftp_security" "this" {
  chroot_users         = true
  anonymous            = false
  anonymous_root_share = ""
}
