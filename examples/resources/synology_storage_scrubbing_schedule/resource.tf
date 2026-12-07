# Scrub /dev/vg1 every 3 months from 7 February 2027, pausing outside
# weekend nights. available_spaces lists the space paths DSM can scrub.
resource "synology_storage_scrubbing_schedule" "this" {
  enabled         = true
  interval_months = 3
  start_time      = "2027-02-07T01:00:00+01:00"
  spaces          = ["/dev/vg1"]

  limit_run_time = true
  run_window = {
    saturday = [0, 1, 2, 3, 4, 5, 22, 23]
    sunday   = [0, 1, 2, 3, 4, 5]
  }
}

output "scrubbable_spaces" {
  value = synology_storage_scrubbing_schedule.this.available_spaces
}
