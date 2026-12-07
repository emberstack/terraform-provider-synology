# Links DSM sends, such as sharing links, point at nas.example.com:443.
resource "synology_webdsm_external_access" "this" {
  hostname   = "nas.example.com"
  https_port = 443
}
