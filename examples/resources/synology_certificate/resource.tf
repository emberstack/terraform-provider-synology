variable "app_private_key" {
  type      = string
  sensitive = true
  ephemeral = true
}

# The key never reaches plan or state. To rotate, change the files and the
# key, and bump private_key_wo_version: the same certificate gets the new
# material, and the services it serves keep it.
resource "synology_certificate" "app" {
  description            = "app.example.com"
  certificate_pem        = file("${path.module}/app.example.com.crt")
  intermediate_pem       = file("${path.module}/chain.pem")
  private_key_wo         = var.app_private_key
  private_key_wo_version = 1
}
