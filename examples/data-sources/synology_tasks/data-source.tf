data "synology_tasks" "all" {}

output "script_task_ids" {
  value = { for t in data.synology_tasks.all.tasks : t.name => t.id if t.type == "script" }
}
