# Stop a container on demand:
# terraform apply -invoke=action.synology_container_stop.worker
action "synology_container_stop" "worker" {
  config {
    name  = "jobs-worker-1"
    force = false

    timeouts {
      invoke = "2m"
    }
  }
}
