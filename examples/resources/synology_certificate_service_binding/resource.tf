# Serve the reverse proxy rule with its own certificate.
resource "synology_certificate_service_binding" "app" {
  subscriber     = "ReverseProxy"
  service        = synology_appportal_reverse_proxy.app.id
  certificate_id = synology_certificate.app.id
}

# FTPS with the same certificate.
resource "synology_certificate_service_binding" "ftps" {
  subscriber     = "smbftpd"
  service        = "ftpd"
  certificate_id = synology_certificate.app.id
}
