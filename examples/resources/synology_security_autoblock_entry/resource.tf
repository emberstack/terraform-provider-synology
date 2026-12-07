# Never block the management network.
resource "synology_security_autoblock_entry" "management" {
  list    = "allow"
  address = "198.51.100.0/24"
}

# Block one address for a week.
resource "synology_security_autoblock_entry" "scanner" {
  list        = "deny"
  address     = "203.0.113.9"
  expire_days = 7
}
