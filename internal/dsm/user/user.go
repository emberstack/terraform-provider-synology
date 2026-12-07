package user

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// User is one local account. Fields DSM did not return are nil.
type User struct {
	Name        *string
	UID         *int64
	Description *string
	Email       *string
	// Expired is DSM's account state: "normal", "now", or an expiry date
	// "Y/n/j".
	Expired *string
	// PasswordNeverExpires is passwd_never_expire.
	PasswordNeverExpires *bool
	// TwoFactor is 2fa_status: whether the account has 2-factor
	// authentication set up.
	TwoFactor *bool
}

// Detail is what get returns for one user beyond the list: fields DSM did
// not return are nil.
type Detail struct {
	Name                 *string
	Expired              *string
	CannotChangePassword *bool
	PasswordNeverExpires *bool
	// PasswordLastChange is in days since 1970-01-01; 0 means the user must
	// change the password at the next sign-in.
	PasswordLastChange *int64
	// PasswordPending is is_password_pending: an invited user who has not
	// set a password yet.
	PasswordPending *bool
	// MemberOf lists the user's groups, users included.
	MemberOf []string
}

// The account states DSM keeps in expired besides a date.
const (
	ExpiredNormal   = "normal"
	ExpiredDisabled = "now"
)

// ExpiryDateLayout is how the provider writes an expiry date; DSM's own is
// "Y/n/j", without leading zeros.
const ExpiryDateLayout = "2006-01-02"

// ExpiryDate reads DSM's expired value: the date, as ExpiryDateLayout, when
// it is one, and "" for "normal", "now" or anything else.
func ExpiryDate(expired string) string {
	parts := strings.Split(expired, "/")
	if len(parts) != 3 {
		return ""
	}

	var n [3]int
	for i, part := range parts {
		v, err := strconv.Atoi(part)
		if err != nil {
			return ""
		}

		n[i] = v
	}

	d := time.Date(n[0], time.Month(n[1]), n[2], 0, 0, 0, 0, time.UTC)
	if d.Year() != n[0] || int(d.Month()) != n[1] || d.Day() != n[2] {
		return ""
	}

	return d.Format(ExpiryDateLayout)
}

// ExpiredValue returns DSM's expired value for a date in ExpiryDateLayout.
func ExpiredValue(date string) (string, error) {
	d, err := time.Parse(ExpiryDateLayout, date)
	if err != nil {
		return "", fmt.Errorf("not a date in the form YYYY-MM-DD")
	}

	return fmt.Sprintf("%d/%d/%d", d.Year(), int(d.Month()), d.Day()), nil
}

// BuiltIn lists the accounts DSM itself relies on. The provider never deletes
// them.
var BuiltIn = map[string]bool{
	"admin": true,
	"guest": true,
}

// Protected reports whether name is a built-in account or the account the
// provider signs in with. Names compare case-insensitively, so the guard errs
// towards refusing.
func Protected(c *client.Client, name string) bool {
	return BuiltIn[strings.ToLower(name)] || IsSessionUser(c, name)
}

// IsSessionUser reports whether name is the account the provider signs in
// with, compared case-insensitively.
func IsSessionUser(c *client.Client, name string) bool {
	return strings.EqualFold(name, c.Username())
}

// List returns every local user.
func List(ctx context.Context, c *client.Client) ([]User, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodList, client.Params{
		"offset":     0,
		"limit":      -1,
		"additional": []string{"uid", "description", "email", "expired", "passwd_never_expire", "2fa_status"},
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodList, data, "users")
	if err != nil {
		return nil, err
	}

	users := make([]User, 0, len(items))
	for _, item := range items {
		users = append(users, User{
			Name:        item.String("name"),
			UID:         item.Int("uid"),
			Description: item.String("description"),
			Email:       item.String("email"),
			Expired:     item.String("expired"),

			PasswordNeverExpires: item.Bool("passwd_never_expire"),
			TwoFactor:            item.Bool("2fa_status"),
		})
	}

	return users, nil
}

// Find returns the user named exactly name, or found=false when the complete
// list does not contain it.
func Find(ctx context.Context, c *client.Client, name string) (User, bool, error) {
	users, err := List(ctx, c)
	if err != nil {
		return User{}, false, err
	}

	for _, u := range users {
		if u.Name != nil && *u.Name == name {
			if u.UID == nil {
				return User{}, false, &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: "DSM lists the user without a uid"}
			}

			return u, true, nil
		}
	}

	return User{}, false, nil
}

// Names returns every local user name.
func Names(ctx context.Context, c *client.Client) ([]string, error) {
	users, err := List(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(users))
	for _, u := range users {
		if u.Name != nil {
			names = append(names, *u.Name)
		}
	}

	return names, nil
}

// detailKeys are the fields get is asked for. Never uid or 2fa_status: get
// answers 3106 to those.
var detailKeys = []string{"description", "email", "expired", "cannot_chg_passwd", "passwd_never_expire", "password_last_change", "is_password_pending", "member_of"}

// Get reads the fields only get returns for the user named name. DSM matches
// get's name case-insensitively, so a reply for another spelling is an error.
// It decides nothing about absence: callers find the user in the list first.
func Get(ctx context.Context, c *client.Client, name string) (Detail, error) {
	var data struct {
		Users []dsm.Object `json:"users"`
	}

	if err := c.Call(ctx, MethodGet, client.Params{"name": name, "additional": detailKeys}, &data); err != nil {
		return Detail{}, err
	}

	if len(data.Users) != 1 {
		return Detail{}, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply does not hold exactly one user"}
	}

	item := data.Users[0]
	if got := item.String("name"); got == nil || *got != name {
		return Detail{}, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply names another user"}
	}

	d := Detail{
		Name:                 item.String("name"),
		Expired:              item.String("expired"),
		CannotChangePassword: item.Bool("cannot_chg_passwd"),
		PasswordNeverExpires: item.Bool("passwd_never_expire"),
		PasswordLastChange:   item.Int("password_last_change"),
		PasswordPending:      item.Bool("is_password_pending"),
	}

	if raw, ok := item["member_of"]; ok {
		var groups []string
		if err := json.Unmarshal(raw, &groups); err == nil {
			d.MemberOf = groups
		}
	}

	return d, nil
}

// PasswordExpiryEnabled reads whether DSM's password expiry is on. While it
// is off, DSM keeps every account's passwd_never_expire true.
func PasswordExpiryEnabled(ctx context.Context, c *client.Client) (bool, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodPasswordExpiryGet, client.Params{}, &data); err != nil {
		return false, err
	}

	enabled := data.Bool("password_expire_enable")
	if enabled == nil {
		return false, &client.UnexpectedReplyError{API: MethodPasswordExpiryGet.API, Method: MethodPasswordExpiryGet.Name, What: "the reply has no password_expire_enable"}
	}

	return *enabled, nil
}
