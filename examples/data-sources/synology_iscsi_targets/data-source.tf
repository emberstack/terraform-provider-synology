data "synology_iscsi_targets" "all" {}

output "target_iqns" {
  value = { for t in data.synology_iscsi_targets.all.targets : t.name => t.iqn }
}
