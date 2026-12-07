data "synology_quota_user" "alice" {
  user = "alice"
}

output "alice_quotas" {
  value = { for q in data.synology_quota_user.alice.quotas : q.share => q.limit_mb }
}
