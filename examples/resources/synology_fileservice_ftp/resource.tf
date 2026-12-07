resource "synology_fileservice_ftp" "this" {
  enabled              = false
  ftps_enabled         = true
  port                 = 21
  idle_timeout         = 300
  custom_passive_ports = true
  passive_port_min     = 55536
  passive_port_max     = 55663
  utf8_mode            = "auto"
}
