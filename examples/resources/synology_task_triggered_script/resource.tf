# Needs allow_script_tasks in the provider block; root-owned tasks also
# allow_root_tasks.
resource "synology_task_triggered_script" "mount_remote" {
  name   = "mount-remote"
  owner  = "root"
  event  = "bootup"
  script = file("${path.module}/mount-remote.sh")
}

# Runs after mount-remote at every boot.
resource "synology_task_triggered_script" "start_agent" {
  name             = "start-agent"
  owner            = "backup"
  event            = "bootup"
  depends_on_tasks = [synology_task_triggered_script.mount_remote.name]
  script           = "/volume1/scripts/agent.sh start"

  notification = {
    emails        = ["ops@example.com"]
    only_on_error = true
  }
}

resource "synology_task_triggered_script" "flush" {
  name   = "flush-before-shutdown"
  owner  = "backup"
  event  = "shutdown"
  script = "/volume1/scripts/flush.sh"
}
