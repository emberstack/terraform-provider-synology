data "synology_certificates" "all" {}

# Certificates that expire within 30 days.
output "expiring" {
  value = [for c in data.synology_certificates.all.certificates : c.description if timecmp(c.not_after, timeadd(plantimestamp(), "720h")) < 0]
}
