# Import an existing image by its path. Only its digest is read: the next plan
# updates it in place, and uploads nothing when DSM's image already matches
# the configuration.
import {
  to = synology_filestation_cloud_init.web
  id = "/vm/web-seed.iso"
}
