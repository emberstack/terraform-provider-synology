# SSH on, with only AEAD ciphers. Telnet off; the SSH port is not changed.
resource "synology_terminal" "this" {
  ssh_enabled    = true
  telnet_enabled = false
  ssh_ciphers    = ["aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"]
}
