resource "synology_fileservice_transfer_log" "this" {
  smb = true
  ftp = true

  smb_operations = {
    create            = true
    write             = true
    move              = true
    delete            = true
    read              = false
    rename            = true
    permission_change = true
  }
}
