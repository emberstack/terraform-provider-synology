# Run a task once after it is created or its script changes, and wait for the
# run to end. Needs allow_script_tasks in the provider block, and Terraform
# 1.14 or later.
resource "synology_task_scheduled_script" "reindex" {
  name   = "reindex"
  owner  = "backup"
  script = file("${path.module}/reindex.sh")

  schedule = {
    frequency = "daily"
    hour      = 3
  }
}

action "synology_task_run" "reindex" {
  config {
    scheduled_task_id = synology_task_scheduled_script.reindex.id

    timeouts {
      invoke = "30m"
    }
  }
}

resource "terraform_data" "reindex_now" {
  input = synology_task_scheduled_script.reindex.script

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_task_run.reindex]
    }
  }
}

# Run a boot-up task's script now, without a reboot, and do not wait.
action "synology_task_run" "agent" {
  config {
    triggered_task_name = "start-agent"
    wait                = false
  }
}
