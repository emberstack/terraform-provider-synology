# Never block the management network.
resource "synology_security_autoblock_entry" "management" {
  list    = "allow"
  address = "198.51.100.0/24"
}

# Keep one address blocked, a week at a time: once the block expires, the next
# apply adds it again. Remove the resource to let it go.
resource "synology_security_autoblock_entry" "scanner" {
  list        = "deny"
  address     = "203.0.113.9"
  expire_days = 7
}
