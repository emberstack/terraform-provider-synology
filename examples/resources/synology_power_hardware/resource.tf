# Run the fans in Cool mode and dim the LEDs; leave either unset to leave it
# as DSM has it.
resource "synology_power_hardware" "this" {
  fan_speed_mode = "coolfan"
  led_brightness = 1
}
