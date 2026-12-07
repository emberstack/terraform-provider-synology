resource "synology_fileservice_ftp_chroot_rules" "this" {
  rules = [
    { group = "users", root = "home" },
    { user = "uploader", root = "incoming" },
  ]
}
