# Import an existing file by its path. Its content is read from DSM into
# content, and so into state, even for a file meant for content_wo: for a
# secret file, delete it and let Terraform create it instead.
import {
  to = synology_filestation_file.config
  id = "/docker/app/config.yaml"
}
