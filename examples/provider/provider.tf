terraform {
  required_providers {
    synology = {
      source = "emberstack/synology"
    }
  }
}

# The password comes from SYNOLOGY_PASSWORD or the file named in
# SYNOLOGY_PASSWORD_FILE, never from configuration. The account must be in
# administrators and must not use 2-factor authentication.
provider "synology" {
  endpoint = "https://nas.example.com:5001"
  username = "terraform"
}
