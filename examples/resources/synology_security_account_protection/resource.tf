resource "synology_security_account_protection" "this" {
  enabled                  = true
  untrusted_attempts       = 5
  untrusted_within_minutes = 1
  untrusted_lock_minutes   = 30
}
