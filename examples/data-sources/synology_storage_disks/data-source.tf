data "synology_storage_disks" "all" {}

output "drive_status" {
  value = { for d in data.synology_storage_disks.all.disks : d.id => d.status }
}
