resource "synology_fileservice_tftp" "this" {
  enabled               = true
  root_folder           = "/pxe/tftp"
  permission            = "read_only"
  allowed_clients_start = "192.0.2.1"
  allowed_clients_end   = "192.0.2.254"
  timeout               = 5
}
