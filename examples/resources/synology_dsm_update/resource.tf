# Let DSM install important updates by itself, on Sundays at 03:30 in its own
# time zone. Applying this changes the settings only; DSM installs on schedule.
resource "synology_dsm_update" "this" {
  auto_update     = "important"
  schedule_days   = [0]
  schedule_hour   = 3
  schedule_minute = 30
}
