resource "synology_universal_search_folder" "manuals" {
  path     = "/docs/manuals"
  name     = "Manuals"
  document = true
}
