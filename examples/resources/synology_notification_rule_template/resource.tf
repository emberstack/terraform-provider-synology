resource "synology_notification_rule_template" "security" {
  name           = "Security"
  enabled_events = ["AutoBlockAdd", "AutoBlockDatabaseRulesWarning"]
}
