data "synology_quota_group" "family" {
  group = "family"
}

output "family_quotas" {
  value = { for q in data.synology_quota_group.family.quotas : q.share => q.limit_mb }
}
