# Import a task by DSM's id, which the synology_tasks data source lists. DSM
# does not keep task names unique, so the id is the import ID.
import {
  to = synology_task_scheduled_script.rotate_logs
  id = "3"
}
