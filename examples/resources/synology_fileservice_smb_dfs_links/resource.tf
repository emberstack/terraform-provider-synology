resource "synology_fileservice_smb" "this" {
  dfs_enabled = true
}

resource "synology_fileservice_smb_dfs_links" "this" {
  links = [
    {
      folder  = "/projects"
      name    = "archive"
      server  = "nas.example.com"
      share   = "archive"
      enabled = true
    },
  ]
}
