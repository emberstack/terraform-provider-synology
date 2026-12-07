resource "synology_filestation_iso" "tools" {
  path         = "${synology_filestation_folder.vm.path}/tools.iso"
  volume_label = "TOOLS"

  files = {
    "README.txt"         = "Tools for the guests.\n"
    "scripts/install.sh" = file("${path.module}/install.sh")
  }

  files_base64 = {
    "bin/agent" = filebase64("${path.module}/agent")
  }
}
