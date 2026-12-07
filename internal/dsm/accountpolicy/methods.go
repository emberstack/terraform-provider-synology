// Package accountpolicy is SYNO.Core.User.PasswordPolicy and
// SYNO.Core.User.UsernamePolicy: the password strength rules DSM applies to
// local accounts, and the user names it advises against (Control Panel > User
// & Group > Advanced).
package accountpolicy

import "github.com/emberstack/terraform-provider-synology/internal/client"

const (
	passwordAPI = "SYNO.Core.User.PasswordPolicy" //nolint:gosec // An API name, not a credential.
	usernameAPI = "SYNO.Core.User.UsernamePolicy"
)

// CodeIncomplete answers a password-policy set whose strong_password object
// is neither empty nor complete: DSM wants all nine of its keys.
const CodeIncomplete = 4203

var codes = map[int]string{CodeIncomplete: "DSM refused the password strength rules"}

// The methods. PasswordPolicy get answers enable_reset_passwd_by_email,
// password_must_change and strong_password: {} while strength rules are off,
// otherwise an object of exclude_username, mixed_case, included_numeric_char,
// included_special_char, exclude_common_password, min_length_enable,
// min_length, exclude_history and history_num, where a DSM that never had
// the two exclude_ keys written leaves them out. set keeps the top-level keys
// it is not sent; strong_password must be {} or carry all nine keys, or DSM
// answers 4203 and changes nothing. The UI's set_all_mustchgpwd, which makes
// every account change its password at the next sign-in, the provider's
// included, is never sent.
//
// UsernamePolicy list answers a bare array of the user names DSM's UI
// refuses for a new or renamed user; get is not offered.
var (
	MethodPasswordGet = client.Method{API: passwordAPI, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodPasswordSet = client.Method{API: passwordAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true, Codes: codes}

	MethodUsernameList = client.Method{API: usernameAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodPasswordGet, MethodPasswordSet, MethodUsernameList}
