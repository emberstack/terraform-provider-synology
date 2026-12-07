variable "chat_webhook_url" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "synology_notification_webhook" "chat" {
  name             = "ops-chat"
  url_wo           = var.chat_webhook_url
  url_wo_version   = 1
  body             = jsonencode({ text = "@@TEXT@@" })
  rule_template_id = 3 # Critical
  prefix           = "[NAS]"
}
