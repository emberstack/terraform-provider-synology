# Manage only the settings you set; the others show what DSM has.
resource "synology_fileservice_smb" "this" {
  enabled            = true
  workgroup          = "WORKGROUP"
  min_protocol       = "smb2"
  max_protocol       = "smb3"
  server_signing     = "client_decides"
  durable_handles    = true
  directory_sort     = true
  veto_files_enabled = true
  veto_files         = "/.DS_Store/Thumbs.db/"
}
