resource "synology_user_password_policy" "this" {
  strength_rules_enabled   = true
  exclude_username         = true
  require_mixed_case       = true
  require_digit            = true
  exclude_common_passwords = true
  min_length_enabled       = true
  min_length               = 12

  # require_special_character is not set, so it is not managed.
}
