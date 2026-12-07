data "synology_package_catalog" "stable" {}

# Packages synology_package can install as they are: free, without the
# installation wizard and without dependencies.
output "installable" {
  value = [
    for p in data.synology_package_catalog.stable.packages : p.name
    if p.quick_install && !p.paid && length(p.depends_on) == 0
  ]
}
