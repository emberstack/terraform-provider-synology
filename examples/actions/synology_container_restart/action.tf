action "synology_container_restart" "web" {
  config {
    name = "app-web-1"
  }
}

# Restart the web container whenever its configuration file changes.
resource "terraform_data" "web_config" {
  input = sha256(synology_filestation_file.web_config.content)

  lifecycle {
    action_trigger {
      events  = [after_update]
      actions = [action.synology_container_restart.web]
    }
  }
}
