# DoS protection on the internet-facing PPPoE link only.
resource "synology_security_dos_protection" "this" {
  adapters = {
    pppoe = true
  }
}
