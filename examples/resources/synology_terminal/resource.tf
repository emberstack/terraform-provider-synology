# SSH on port 2222, with only AEAD ciphers. Telnet off.
resource "synology_terminal" "this" {
  ssh_enabled    = true
  ssh_port       = 2222
  telnet_enabled = false
  ssh_ciphers    = ["aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"]
}
