package security

import (
	"context"
	"errors"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// AutoBlock is Auto Block's settings. A field DSM did not return is nil.
type AutoBlock struct {
	Enabled       *bool
	Attempts      *int64
	WithinMinutes *int64
	// ExpireDays is how long a block lasts; 0 means for ever.
	ExpireDays *int64
}

// GetAutoBlock reads Auto Block's settings.
func GetAutoBlock(ctx context.Context, c *client.Client) (AutoBlock, error) {
	var o dsm.Object

	if err := c.Call(ctx, MethodAutoBlockGet, client.Params{}, &o); err != nil {
		return AutoBlock{}, err
	}

	return AutoBlock{Enabled: o.Bool("enable"), Attempts: o.Int("attempts"), WithinMinutes: o.Int("within_mins"), ExpireDays: o.Int("expire_day")}, nil
}

// SetAutoBlock writes s whole: DSM wants every setting in one write. Blocks
// expire when ExpireDays is above 0. Every field must be set.
func SetAutoBlock(ctx context.Context, c *client.Client, s AutoBlock) error {
	if s.Enabled == nil || s.Attempts == nil || s.WithinMinutes == nil || s.ExpireDays == nil {
		return &client.RequestError{API: MethodAutoBlockSet.API, Method: MethodAutoBlockSet.Name, What: "every Auto Block setting is needed"}
	}

	p := client.Params{
		"enable": *s.Enabled, "attempts": *s.Attempts, "within_mins": *s.WithinMinutes, "enable_expire": *s.ExpireDays > 0,
	}

	if *s.ExpireDays > 0 {
		p["expire_day"] = *s.ExpireDays
	}

	return c.Call(ctx, MethodAutoBlockSet, p, nil)
}

// The Auto Block lists.
const (
	ListAllow = "allow"
	ListDeny  = "deny"
	// listNone is what Rules get answers for an address neither list holds.
	listNone = "NA"
)

// Entry is one address on an Auto Block list.
type Entry struct {
	List    string
	Address string
	// CreatedAt and ExpiresAt are epoch seconds; ExpiresAt 0 means never.
	CreatedAt *int64
	ExpiresAt *int64
	Public    *bool
	Country   *string
}

// entriesPage is how many entries one list call asks for.
const entriesPage = 500

// errListChanged reports a list that changed while it was read page by page.
var errListChanged = errors.New("the list changed while it was read")

// Entries returns every entry of list, reading page by page until the reply's
// total is reached. A list that changes while it is read (its total moves,
// or a page comes short or repeats an address), as when DSM blocks an address
// meanwhile, is read once more from the start; changing again, it is an
// error.
func Entries(ctx context.Context, c *client.Client, list string) ([]Entry, error) {
	out, err := entries(ctx, c, list)
	if errors.Is(err, errListChanged) {
		out, err = entries(ctx, c, list)
	}

	if errors.Is(err, errListChanged) {
		return nil, &client.UnexpectedReplyError{API: MethodRulesList.API, Method: MethodRulesList.Name,
			What: "the " + list + " list changed while it was read (its pages do not add up to its total), twice; try again"}
	}

	return out, err
}

func entries(ctx context.Context, c *client.Client, list string) ([]Entry, error) {
	var (
		out   []Entry
		total *int64
	)

	seen := map[string]bool{}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodRulesList.API, Method: MethodRulesList.Name, What: what}
	}

	for {
		var data struct {
			Items *[]dsm.Object `json:"ip_info"`
			Total *int64        `json:"total"`
		}

		params := client.Params{"type": list, "offset": len(out), "limit": entriesPage}
		if err := c.Call(ctx, MethodRulesList, params, &data); err != nil {
			return nil, err
		}

		if data.Items == nil || data.Total == nil {
			return nil, unexpected("the reply lacks ip_info or total")
		}

		if total != nil && *total != *data.Total {
			return nil, errListChanged
		}

		total = data.Total

		for _, o := range *data.Items {
			address := o.String("ip")
			if address == nil || *address == "" {
				return nil, unexpected("an entry lacks its ip")
			}

			if seen[*address] {
				return nil, errListChanged
			}

			seen[*address] = true

			out = append(out, Entry{
				List: list, Address: *address, CreatedAt: o.Int("record_date"), ExpiresAt: o.Int("expire_date"),
				Public: o.Bool("is_public_ip"), Country: o.String("country"),
			})
		}

		switch n := int64(len(out)); {
		case n == *total:
			return out, nil
		case n > *total || len(*data.Items) == 0:
			return nil, errListChanged
		}
	}
}

// FindEntry returns the entry for address on list, or found=false when the
// complete list does not hold it.
func FindEntry(ctx context.Context, c *client.Client, list, address string) (Entry, bool, error) {
	entries, err := Entries(ctx, c, list)
	if err != nil {
		return Entry{}, false, err
	}

	for _, e := range entries {
		if e.Address == address {
			return e, true, nil
		}
	}

	return Entry{}, false, nil
}

// ListOf returns the list that holds address, ListAllow or ListDeny, or ""
// when neither does: DSM's own lookup.
func ListOf(ctx context.Context, c *client.Client, address string) (string, error) {
	var data struct {
		Type *string `json:"type"`
	}

	if err := c.Call(ctx, MethodRulesGet, client.Params{"ip": address}, &data); err != nil {
		return "", err
	}

	switch {
	case data.Type == nil:
		return "", &client.UnexpectedReplyError{API: MethodRulesGet.API, Method: MethodRulesGet.Name, What: "the reply has no type"}
	case *data.Type == ListAllow || *data.Type == ListDeny:
		return *data.Type, nil
	case *data.Type == listNone:
		return "", nil
	default:
		return "", &client.UnexpectedReplyError{API: MethodRulesGet.API, Method: MethodRulesGet.Name, What: "the reply's type is not allow, deny or NA"}
	}
}

// AddEntry puts address on list. On the block list, blockDays above 0 makes
// the block expire after that many days. overwrite is false: an address the
// other list holds stays there.
func AddEntry(ctx context.Context, c *client.Client, list, address string, blockDays int64) error {
	return c.Call(ctx, MethodRulesCreate, client.Params{
		"type": list, "ip": []string{address}, "block_days": blockDays, "overwrite": false,
	}, nil)
}

// RemoveEntry takes address off list. DSM answers CodeNotListed when the
// list does not hold it.
func RemoveEntry(ctx context.Context, c *client.Client, list, address string) error {
	return c.Call(ctx, MethodRulesDelete, client.Params{"type": list, "ip": []string{address}}, nil)
}
