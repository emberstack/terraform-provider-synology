# Let the help desk group manage local accounts and watch the system, without
# making its members administrators.
resource "synology_delegated_roles" "helpdesk" {
  principal_type = "group"
  name           = synology_group.helpdesk.name
  roles          = ["local_account", "system_monitoring"]
}
