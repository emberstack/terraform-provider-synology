data "synology_network_bonds" "all" {}

output "bond_members" {
  value = { for b in data.synology_network_bonds.all.bonds : b.name => b.members }
}
