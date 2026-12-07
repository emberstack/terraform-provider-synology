variable "report_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "synology_filestation_sharing_link" "report" {
  path                = "/${synology_share.public.name}/reports/2026.pdf"
  password_wo         = var.report_password
  password_wo_version = 1
  expires_at          = "2026-12-31 23:59:59"
  access_limit        = 50
}

# For colleagues with a DSM account: they sign in to open it.
resource "synology_filestation_sharing_link" "team" {
  path           = "/${synology_share.public.name}/team"
  allowed_groups = ["staff"]
}

# The URL opens the link: keep it sensitive wherever it goes.
output "report_url" {
  value     = synology_filestation_sharing_link.report.url
  sensitive = true
}
