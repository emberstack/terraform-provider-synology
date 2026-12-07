data "synology_package_eula" "pdf_viewer" {
  name = "PDFViewer"
}

output "pdf_viewer_has_eula" {
  value = data.synology_package_eula.pdf_viewer.has_eula
}
