data "synology_iscsi_luns" "all" {}

output "unmapped_luns" {
  value = [for l in data.synology_iscsi_luns.all.luns : l.name if !l.mapped]
}
