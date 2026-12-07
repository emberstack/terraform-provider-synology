# Reclaim deleted snapshots' space only at night, 00:00 to 05:59, every day.
locals {
  nights = [0, 1, 2, 3, 4, 5]
}

resource "synology_storage_space_reclamation_schedule" "this" {
  limit_run_time = true
  run_window = {
    sunday    = local.nights
    monday    = local.nights
    tuesday   = local.nights
    wednesday = local.nights
    thursday  = local.nights
    friday    = local.nights
    saturday  = local.nights
  }
}
