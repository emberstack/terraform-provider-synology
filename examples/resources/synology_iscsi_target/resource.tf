variable "chap_password" {
  type      = string
  sensitive = true
  ephemeral = true
}

resource "synology_iscsi_target" "hypervisors" {
  name = "hypervisors"
  iqn  = "iqn.2000-01.com.example:nas.hypervisors"

  chap_user = "hypervisor"
  # Write-only: never stored in state or plan. Change the version to send a
  # new password.
  chap_password_wo         = var.chap_password
  chap_password_wo_version = 1

  lun_uuids = [synology_iscsi_lun.vm_disks.uuid]
}
