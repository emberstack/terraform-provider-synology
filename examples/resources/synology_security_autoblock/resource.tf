resource "synology_security_autoblock" "this" {
  enabled        = true
  attempts       = 10
  within_minutes = 5
  expire_days    = 0 # blocked until removed from the block list
}
