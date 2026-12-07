resource "synology_fileservice_nfs_advanced" "this" {
  read_size            = 32768
  write_size           = 32768
  custom_ports_enabled = true
  statd_port           = 4000
  nlm_port             = 4001
}
