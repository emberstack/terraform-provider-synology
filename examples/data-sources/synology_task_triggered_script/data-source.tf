# One boot-up or shutdown task by name, script included.
data "synology_task_triggered_script" "start_agent" {
  name = "start-agent"
}

output "start_agent_runs_after" {
  value = data.synology_task_triggered_script.start_agent.depends_on_tasks
}
