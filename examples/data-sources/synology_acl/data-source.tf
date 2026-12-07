data "synology_acl" "films" {
  path = "/media/films"
}

output "explicit_entries" {
  value = [for e in data.synology_acl.films.entries : e if e.level == 0]
}
