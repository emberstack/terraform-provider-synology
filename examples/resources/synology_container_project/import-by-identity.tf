# Import an existing project by its name, as with a string id: its compose
# file is saved as content, so it is in state.
import {
  to = synology_container_project.app
  identity = {
    name = "app"
  }
}
