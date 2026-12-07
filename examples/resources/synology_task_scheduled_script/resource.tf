# Script tasks need the provider's opt-in, and root-owned ones a second one:
#
# provider "synology" {
#   allow_script_tasks = true
#   allow_root_tasks   = true
# }

# Every night at 02:30, as the backup account, with mail on failure.
resource "synology_task_scheduled_script" "rotate_logs" {
  name   = "rotate-logs"
  owner  = "backup"
  script = file("${path.module}/rotate-logs.sh")

  schedule = {
    frequency = "daily"
    hour      = 2
    minute    = 30
  }

  notification = {
    emails        = ["ops@example.com"]
    only_on_error = true
  }
}

# The first Sunday of the month, every 15 minutes from 08:00 until 11:45, as
# root. The script embeds a secret, so it is write-only.
resource "synology_task_scheduled_script" "sync" {
  name              = "sync"
  owner             = "root"
  script_wo         = "rsync --password-file=/root/.pw /volume1/data/ backup.example.com::data"
  script_wo_version = 1

  schedule = {
    frequency            = "monthly"
    days_of_week         = ["sunday"]
    weeks_of_month       = ["first"]
    hour                 = 8
    repeat_every_minutes = 15
    repeat_until_hour    = 11
  }
}

# Once a year on a date, disabled for now.
resource "synology_task_scheduled_script" "yearly_report" {
  name    = "yearly-report"
  owner   = "backup"
  enabled = false
  script  = "/volume1/scripts/report.sh"

  schedule = {
    frequency   = "date"
    date        = "2027-01-02"
    date_repeat = "yearly"
    hour        = 6
  }
}
