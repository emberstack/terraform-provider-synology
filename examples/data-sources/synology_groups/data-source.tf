data "synology_groups" "all" {}

output "group_ids" {
  value = { for g in data.synology_groups.all.groups : g.name => g.gid }
}
