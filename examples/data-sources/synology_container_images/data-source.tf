data "synology_container_images" "all" {}

output "images" {
  value = flatten([for i in data.synology_container_images.all.images : [for t in i.tags : "${i.repository}:${t}"]])
}
