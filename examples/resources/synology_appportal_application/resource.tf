# Serve File Station at https://nas.example.com:5001/files.
resource "synology_appportal_application" "file_station" {
  application_id = "SYNO.SDS.App.FileStation3.Instance"
  alias          = "files"
}
