data "synology_system_info" "nas" {}

# Warn when DSM runs a release the provider is not tested against.
check "tested_dsm_release" {
  assert {
    condition     = data.synology_system_info.nas.tested
    error_message = "DSM runs ${data.synology_system_info.nas.version}; the provider is tested against DSM 7.4.1-90080 Update 2."
  }
}

output "dsm_version" {
  value = data.synology_system_info.nas.version
}
