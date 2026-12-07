# The certificate that covers app.example.com, such as a wildcard one.
data "synology_certificate" "app" {
  domain = "app.example.com"
}

resource "synology_certificate_service_binding" "app" {
  subscriber     = "ReverseProxy"
  service        = synology_appportal_reverse_proxy.app.id
  certificate_id = data.synology_certificate.app.id
}
