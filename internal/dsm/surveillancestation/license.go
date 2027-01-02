package surveillancestation

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// DefaultLicenseKey is the key of the entry that holds the licences the model
// comes with.
const DefaultLicenseKey = "default"

// License is one camera licence key Surveillance Station holds.
type License struct {
	ID int64
	// Key is the licence key, in capitals; DefaultLicenseKey for the
	// licences the model comes with.
	Key string
	// Quota is how many cameras the key allows.
	Quota int64
	// InstalledAt and ExpiresAt are epoch seconds, nil for none.
	InstalledAt, ExpiresAt *int64
	Expired                bool
}

// Default reports whether l holds the licences the model comes with.
func (l License) Default() bool {
	return l.Key == DefaultLicenseKey
}

// ListLicenses returns every licence key Surveillance Station holds, and the
// entry of the licences the model comes with when it lists one, sorted by id.
func ListLicenses(ctx context.Context, c *client.Client) ([]License, error) {
	m := MethodLicenseList

	var data json.RawMessage

	if err := c.Call(ctx, m, client.Params{}, &data); err != nil {
		return nil, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
	}

	var top struct {
		License    *[]dsm.Object `json:"license"`
		LicenseNum *int64        `json:"license_num"`
	}

	if err := json.Unmarshal(data, &top); err != nil || top.LicenseNum == nil {
		return nil, unexpected("the reply is not an object with license_num")
	}

	// Without a key, Surveillance Station leaves the list out and counts the
	// entry of the licences the model comes with alone.
	if top.License == nil {
		if *top.LicenseNum > 1 {
			return nil, unexpected("the reply counts licence keys but has no license array")
		}

		return []License{}, nil
	}

	// The provider decides absence from this list: it must be complete.
	if *top.LicenseNum != int64(len(*top.License)) {
		return nil, unexpected("the license list is incomplete: license_num differs from the licences returned")
	}

	out := make([]License, 0, len(*top.License))

	for _, o := range *top.License {
		l, what := decodeLicense(o)
		if what != "" {
			return nil, unexpected(what)
		}

		out = append(out, l)
	}

	slices.SortFunc(out, func(a, b License) int { return int(a.ID - b.ID) })

	return out, nil
}

// decodeLicense reads one licence of the list, or says what it lacks.
func decodeLicense(o dsm.Object) (License, string) {
	if o == nil {
		return License{}, "the license list holds an item that is not an object"
	}

	id, key, quota := o.Int("id"), o.String("key"), o.Int("quota")
	if id == nil || key == nil || quota == nil {
		return License{}, "a licence lacks its id, key or quota"
	}

	moment := func(name string) *int64 {
		if v := o.Int(name); v != nil && *v > 0 {
			return v
		}

		return nil
	}

	expired := o.Bool("isExpired")

	return License{
		ID:          *id,
		Key:         *key,
		Quota:       *quota,
		InstalledAt: moment("install_date"),
		ExpiresAt:   moment("expired_date"),
		Expired:     expired != nil && *expired,
	}, ""
}

// FindLicense returns the licence with id, or found=false when the complete
// list does not contain it.
func FindLicense(ctx context.Context, c *client.Client, id int64) (License, bool, error) {
	all, err := ListLicenses(ctx, c)
	if err != nil {
		return License{}, false, err
	}

	for _, l := range all {
		if l.ID == id {
			return l, true, nil
		}
	}

	return License{}, false, nil
}

// LicenseWithKey returns the licence whose key is key, compared without
// regard to case as Surveillance Station's page does, or found=false.
func LicenseWithKey(all []License, key string) (License, bool) {
	for _, l := range all {
		if strings.EqualFold(l.Key, key) {
			return l, true
		}
	}

	return License{}, false
}

// AddLicense verifies key, as Surveillance Station's page always does first,
// then activates it with Synology's activation server and adds it
// to this recording server. A key the verification refuses is not sent to
// AddKey, and a reply that lists the key as not activated is an error.
func AddLicense(ctx context.Context, c *client.Client, key string) error {
	p := client.Params{"licenseList": []string{key}, "serverId": 0}

	// The verification sends the key out too: the guard decides first.
	if err := c.CheckWrite(MethodLicenseAdd, p); err != nil {
		return err
	}

	var verified dsm.Object

	// A failed verification changes nothing: the add was never sent.
	if err := c.Call(ctx, MethodLicenseVerify, p, &verified); err != nil {
		return &client.NotSentError{API: MethodLicenseAdd.API, Method: MethodLicenseAdd.Name, Err: err}
	}

	if blocked := verified.String("blacklist"); blocked != nil && *blocked != "" {
		return &KeyRefusedError{Why: "Synology's activation server counts more activations of it than it allows"}
	}

	if cameras := verified.Int("verify_key"); cameras == nil || *cameras < 1 {
		return &KeyRefusedError{Why: "Surveillance Station does not take it for a licence key"}
	}

	var reply dsm.Object

	if err := c.Call(ctx, MethodLicenseAdd, p, &reply); err != nil {
		return err
	}

	if failed := reply.String("activationErrorList"); failed != nil && *failed != "" {
		return &KeyRefusedError{Why: "Surveillance Station did not activate it"}
	}

	return nil
}

// KeyRefusedError reports a licence key Surveillance Station did not add, and
// why. It never holds the key.
type KeyRefusedError struct {
	Why string
}

func (e *KeyRefusedError) Error() string {
	return licenseAPI + ": the licence key was not added: " + e.Why
}

// SafeError marks the message as free of secrets.
func (e *KeyRefusedError) SafeError() {}

// DeleteLicense removes the licence with id and gives its key back to
// Synology's activation server.
func DeleteLicense(ctx context.Context, c *client.Client, id int64) error {
	return c.Call(ctx, MethodLicenseDelete, client.Params{"lic_list": strconv.FormatInt(id, 10)}, nil)
}
