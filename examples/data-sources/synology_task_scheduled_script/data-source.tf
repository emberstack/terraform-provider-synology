# One scheduled script task by DSM's id, script included.
data "synology_task_scheduled_script" "rotate_logs" {
  id = 3
}

output "rotate_logs_schedule" {
  value = data.synology_task_scheduled_script.rotate_logs.schedule
}
