data "synology_storage_pools" "all" {}

output "pool_status" {
  value = { for p in data.synology_storage_pools.all.pools : p.id => p.status }
}
