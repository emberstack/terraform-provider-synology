resource "synology_surveillancestation_camera" "entrance" {
  name   = "entrance"
  host   = "192.0.2.20"
  port   = 443
  vendor = "HIKVISION"
  model  = "DS-2CD2043G0-I"
}

# Four hours of the entrance in a minute, kept for 180 days.
resource "synology_surveillancestation_time_lapse_task" "entrance" {
  name             = "entrance"
  camera_id        = synology_surveillancestation_camera.entrance.id
  compression_rate = 240
}

# The same, but at the speed it was recorded while something moves, and kept
# until the videos take 50 GB.
resource "synology_surveillancestation_time_lapse_task" "entrance_events" {
  name             = "entrance-events"
  camera_id        = synology_surveillancestation_camera.entrance.id
  compression_rate = 240

  event_rate = 1
  events     = ["motion", "intrusion"]

  keep_days    = 0
  keep_size_gb = 50
}
