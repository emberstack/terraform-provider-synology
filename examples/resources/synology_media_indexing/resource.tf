# Index at weekends from 01:00 to 06:00 only.
resource "synology_media_indexing" "this" {
  thumbnail_quality   = "high"
  schedule_mode       = "schedule"
  schedule_days       = [0, 6]
  schedule_start_hour = 1
  schedule_hours      = 5
}
