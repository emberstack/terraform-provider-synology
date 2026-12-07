action "synology_container_start" "worker" {
  config {
    name = "jobs-worker-1"
  }
}

# Start the worker after every change of the job definition, or run it on
# demand with: terraform apply -invoke=action.synology_container_start.worker
resource "terraform_data" "jobs" {
  input = filesha256("${path.module}/jobs.yaml")

  lifecycle {
    action_trigger {
      events  = [after_create, after_update]
      actions = [action.synology_container_start.worker]
    }
  }
}
