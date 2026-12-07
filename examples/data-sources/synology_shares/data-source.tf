data "synology_shares" "all" {}

output "share_names" {
  value = data.synology_shares.all.shares[*].name
}

output "missing_shares" {
  value = [for s in data.synology_shares.all.shares : s.name if s.missing == true]
}
