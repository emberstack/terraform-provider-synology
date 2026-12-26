resource "synology_fileservice_smb" "this" {
  max_protocol          = "smb3"
  opportunistic_locking = true
  smb2_leases           = true
  durable_handles       = true
}

resource "synology_fileservice_time_machine" "this" {
  smb_enabled = true
  shares      = ["timemachine"]

  # DSM's own page sets the SMB settings above with Time Machine over SMB.
  depends_on = [synology_fileservice_smb.this]
}
