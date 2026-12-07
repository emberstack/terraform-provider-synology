variable "smtp_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

# Change smtp_password_wo_version to send a new password.
resource "synology_notification_mail" "this" {
  enabled                  = true
  smtp_server              = "smtp.example.com"
  smtp_port                = 587
  smtp_tls                 = true
  verify_certificate       = true
  smtp_auth_enabled        = true
  smtp_username            = "nas@example.com"
  smtp_password_wo         = var.smtp_password
  smtp_password_wo_version = 1
  sender_email             = "nas@example.com"
  sender_name              = "NAS"
  subject_prefix           = "[NAS]"
  send_welcome_mail        = false
}
