resource "synology_fileservice_nfs" "this" {
  enabled      = true
  max_protocol = "nfs4.1"
}
