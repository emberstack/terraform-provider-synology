# Deduplicate only at night, 01:00 to 05:59, every day.
locals {
  nights = [1, 2, 3, 4, 5]
}

resource "synology_storage_dedupe_schedule" "this" {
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
