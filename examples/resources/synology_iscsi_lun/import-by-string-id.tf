# Import an existing LUN by its name. It is imported with
# deletion_protection = true.
import {
  to = synology_iscsi_lun.vm_disks
  id = "vm-disks"
}
