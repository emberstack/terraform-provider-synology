resource "synology_group_members" "docker_admins" {
  group = synology_group.docker_admins.name

  # Authoritative: a member DSM has that is not listed here is removed.
  members = [
    synology_user.backup.name,
  ]
}
