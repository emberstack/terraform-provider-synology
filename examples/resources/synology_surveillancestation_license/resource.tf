variable "camera_license_key" {
  description = "A Surveillance Station licence key, as written on its card, such as ABCDE-FGHIJ-KLMNO-PQRST."
  type        = string
  sensitive   = true
}

# Activates the key with Synology's activation server and adds it. A destroy
# gives the key back, so another NAS can add it; deletion_protection, on by
# default, refuses it until it is turned off. The key goes in as Surveillance
# Station lists it: capitals and digits, without the dashes.
resource "synology_surveillancestation_license" "cameras" {
  key = upper(replace(var.camera_license_key, "-", ""))
}

# Cameras take a licence each: add them after the licence.
resource "synology_surveillancestation_camera" "entrance" {
  name   = "entrance"
  host   = "192.0.2.20"
  port   = 443
  vendor = "HIKVISION"
  model  = "DS-2CD2043G0-I"

  depends_on = [synology_surveillancestation_license.cameras]
}
