data "synology_appportal_reverse_proxies" "all" {}

output "proxied_hosts" {
  value = [for r in data.synology_appportal_reverse_proxies.all.rules : r.source.hostname]
}
