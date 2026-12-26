resource "synology_app_privileges" "ftp" {
  app_id = "SYNO.FTP"

  # The default privilege. Leave it out to keep what DSM has.
  everyone = { access = "deny" }

  # Authoritative for local users and groups.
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
