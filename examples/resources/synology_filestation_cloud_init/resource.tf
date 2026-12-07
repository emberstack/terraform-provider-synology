resource "synology_filestation_cloud_init" "web" {
  path = "${synology_filestation_folder.vm.path}/web-seed.iso"

  user_data = <<-EOT
    #cloud-config
    hostname: web
    ssh_authorized_keys:
      - ${file("${path.module}/id_ed25519.pub")}
  EOT

  meta_data = "instance-id: web-1"

  network_config = yamlencode({
    version   = 2
    ethernets = { eth0 = { dhcp4 = true } }
  })
}

variable "web_password_hash" {
  type      = string
  sensitive = true
  ephemeral = true
}

# User data with a secret: user_data_wo never reaches plan or state, and the
# image is built and sent again only when user_data_wo_version changes.
resource "synology_filestation_cloud_init" "db" {
  path                 = "${synology_filestation_folder.vm.path}/db-seed.iso"
  user_data_wo         = "#cloud-config\npassword: ${var.web_password_hash}\n"
  user_data_wo_version = 1
  meta_data            = "instance-id: db-1"
}
