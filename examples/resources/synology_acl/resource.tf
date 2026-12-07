resource "synology_acl" "films" {
  path           = "/media/films"
  inherit_parent = true

  # Authoritative for the explicit entries; inherited entries stay as they are.
  entries = [
    {
      principal_type = "group"
      principal      = synology_group.family.name
      type           = "allow"
      permissions    = ["read_data", "exe_file", "read_attr", "read_ext_attr", "read_perm"]
    },
    {
      principal_type = "user"
      principal      = synology_user.guest_viewer.name
      type           = "deny"
      permissions    = ["delete", "delete_sub"]
      applies_to     = ["child_files", "child_folders"]
    },
  ]
}
