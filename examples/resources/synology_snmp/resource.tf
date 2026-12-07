# SNMPv3 only, with authentication and encryption. The passwords are
# write-only: change a version to send its password again.
resource "synology_snmp" "this" {
  enabled       = true
  v1v2c_enabled = false

  v3_enabled                     = true
  v3_username                    = "monitor"
  v3_auth_protocol               = "SHA"
  v3_auth_password_wo            = var.snmp_auth_password
  v3_auth_password_wo_version    = 1
  v3_privacy_enabled             = true
  v3_privacy_protocol            = "AES"
  v3_privacy_password_wo         = var.snmp_privacy_password
  v3_privacy_password_wo_version = 1

  location = "Rack 2, server room"
  contact  = "ops@example.com"
}

variable "snmp_auth_password" {
  type      = string
  sensitive = true
}

variable "snmp_privacy_password" {
  type      = string
  sensitive = true
}
