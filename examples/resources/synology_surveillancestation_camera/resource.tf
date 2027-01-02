variable "camera_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

# A camera that records all the time and keeps 30 days of recordings.
resource "synology_surveillancestation_camera" "entrance" {
  name   = "entrance"
  host   = "192.0.2.20"
  port   = 443
  vendor = "HIKVISION"
  model  = "DS-2CD2043G0-I"

  username            = "recorder"
  password_wo         = var.camera_password
  password_wo_version = 1
  https_enabled       = true
}

# A camera that records on chosen events only, in its wide field of view at a
# fixed resolution, and keeps at most 200 GB.
resource "synology_surveillancestation_camera" "yard" {
  name   = "yard"
  host   = "192.0.2.21"
  port   = 80
  vendor = "D-Link"
  model  = "DCS-4602EV"

  username            = "recorder"
  password_wo         = var.camera_password
  password_wo_version = 1

  field_of_view = "16:9"
  resolution    = "1280x720"
  frame_rate    = 30

  recording_mode  = "custom_1"
  custom_1_events = ["motion", "tampering", "digital_input"]

  pre_record_seconds  = 10
  post_record_seconds = 30
  keep_days           = 0
  keep_size_gb        = 200
}
