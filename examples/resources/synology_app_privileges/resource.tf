resource "synology_app_privileges" "ftp" {
  app_id = "SYNO.FTP"

  # Authoritative for local users and groups; the default privilege
  # (everyone) is left as it is.
  users = {
    (synology_user.backup.name) = {
      access    = "custom"
      allow_ips = ["192.0.2.0/255.255.255.0"]
    }
  }

  groups = {
    (synology_group.docker_admins.name) = { access = "deny" }
  }
}
