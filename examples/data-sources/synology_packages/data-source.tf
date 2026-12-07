data "synology_packages" "installed" {}

output "running_packages" {
  value = [for p in data.synology_packages.installed.packages : p.name if p.running]
}
