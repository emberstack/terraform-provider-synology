# Install PDF Viewer from Package Center's catalogue and keep it running.
resource "synology_package" "pdf_viewer" {
  name    = "PDFViewer"
  running = true
}
