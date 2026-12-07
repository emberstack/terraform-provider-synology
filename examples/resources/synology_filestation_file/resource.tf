resource "synology_filestation_file" "config" {
  path    = "${synology_filestation_folder.app.path}/config.yaml"
  content = file("${path.module}/config.yaml")
}

variable "app_token" {
  type      = string
  sensitive = true
  ephemeral = true
}

# A file with secrets: content_wo never reaches plan or state, and is sent
# again only when content_wo_version changes.
resource "synology_filestation_file" "env" {
  path               = "${synology_filestation_folder.app.path}/.env"
  content_wo         = "TOKEN=${var.app_token}"
  content_wo_version = 1
}

# Binary content: content_base64 keeps the bytes exact, and md5 is known at
# plan time.
resource "synology_filestation_file" "logo" {
  path           = "${synology_filestation_folder.app.path}/static/logo.png"
  content_base64 = filebase64("${path.module}/logo.png")
  create_parents = true
}
