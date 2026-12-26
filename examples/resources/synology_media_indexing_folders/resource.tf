# Authoritative: DSM stops indexing any other folder, except its default
# folders, which it keeps as they are unless they are listed here.
resource "synology_media_indexing_folders" "this" {
  folders = [
    {
      path  = "/photo/2026"
      name  = "Photos 2026"
      photo = true
      music = false
      video = true
    },
  ]
}
