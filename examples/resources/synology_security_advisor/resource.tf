# Scan against the business baseline every Monday and Thursday at 03:30.
resource "synology_security_advisor" "this" {
  baseline          = "company"
  schedule_enabled  = true
  schedule_weekdays = [1, 4]
  schedule_hour     = 3
  schedule_minute   = 30
}
