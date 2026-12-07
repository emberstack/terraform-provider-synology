# A 100 GiB thin LUN on a Btrfs volume. Present it to initiators with
# synology_iscsi_target's lun_uuids.
resource "synology_iscsi_lun" "vm_disks" {
  name        = "vm-disks"
  location    = "/volume1"
  size_bytes  = 100 * 1073741824
  description = "Hypervisor datastore"
}
