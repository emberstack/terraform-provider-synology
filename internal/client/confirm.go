package client

import (
	"context"
	"errors"
)

// ConfirmParam is the parameter that carries a password confirmation to the
// write that needs it.
const ConfirmParam = "SynoConfirmPWToken"

// methodConfirm asks DSM to confirm the signed-in account's password again,
// as its UI does before some writes. It changes nothing, so it is a read: it
// is not guarded and may be sent again after a new sign-in.
var methodConfirm = Method{
	API: "SYNO.Core.User.PasswordConfirm", Name: "auth", Versions: []int{2}, Format: FormatJSON, Kind: KindRead,
}

// ConfirmPassword confirms the configured password in the current session
// and returns DSM's confirmation token, which a following write in the same
// session sends as its ConfirmParam parameter. The token is never cached:
// call it right before each write that needs it.
//
// A DSM error the confirmation answers counts as a refusal, such as for a
// wrong password, and is kept: every later call returns it without asking
// DSM, so a password costs at most one failed confirmation (AdoptPassword
// starts afresh). A transient answer
// (Transient: busy, a lost session) refused nothing and is not kept, nor is
// a failed sign-in before the confirmation: the session keeps a rejected
// sign-in itself.
func (c *Client) ConfirmPassword(ctx context.Context) (Secret, error) {
	c.confirmMu.Lock()
	defer c.confirmMu.Unlock()

	password, passwordGen := c.currentPassword()

	if c.confirmRefusal != nil && c.confirmRefusedGen == passwordGen {
		return Secret{}, c.confirmRefusal
	}

	if password.IsZero() {
		return Secret{}, &ConfigError{What: "DSM credentials are not set: " + c.credentialsHint}
	}

	var reply struct {
		Token string `json:"SynoConfirmPWToken"`
	}

	err := c.Call(ctx, methodConfirm, Params{"password": password}, &reply)

	var apiErr *APIError
	// DSM answers a wrong password with 3121. Every other answer of the
	// confirmation but a transient one counts as a refusal too. An error of
	// another API is the sign-in's or the API list's, which refused no
	// password.
	if errors.As(err, &apiErr) && apiErr.API == methodConfirm.API && !Transient(err) {
		c.confirmRefusal, c.confirmRefusedGen = err, passwordGen
	}

	if err != nil {
		return Secret{}, err
	}

	if reply.Token == "" {
		return Secret{}, &UnexpectedReplyError{API: methodConfirm.API, Method: methodConfirm.Name, What: "the reply has no confirmation token"}
	}

	return NewSecret(reply.Token), nil
}
