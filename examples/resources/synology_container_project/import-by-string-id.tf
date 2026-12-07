# Import an existing project by its name. It is imported with its compose file
# as content, so the file, secrets included, is in state; a configuration that
# uses compose_file instead shows that content as removed in the first plan.
# Switching to spec or compose_file is an in-place update: with compose_file,
# or a spec whose rendering matches DSM's file byte for byte, nothing is
# written; otherwise the rendering is written and the project rebuilt.
import {
  to = synology_container_project.app
  id = "app"
}
