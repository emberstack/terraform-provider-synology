package region

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// ModeNTP is the time mode in which DSM sets its clock from an NTP server.
const ModeNTP = "ntp"

// Time is the time zone and NTP setting. A nil field is one DSM did not
// return; SetTime refuses it. The clock DSM also answers is never kept.
type Time struct {
	// Mode is "ntp", or "manual" when the clock is set by hand.
	Mode *string
	// Server is the NTP server, which DSM keeps in manual mode too.
	Server     *string
	Timezone   *string
	DateFormat *string
	TimeFormat *string
}

// GetTime reads the time zone, the NTP server and the formats.
func GetTime(ctx context.Context, c *client.Client) (Time, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodNTPGet, client.Params{}, &o); err != nil {
		return Time{}, err
	}

	return Time{
		Mode:       o.String("enable_ntp"),
		Server:     o.String("server"),
		Timezone:   o.String("timezone"),
		DateFormat: o.String("date_format"),
		TimeFormat: o.String("time_format"),
	}, nil
}

// Zone is one time zone DSM offers.
type Zone struct {
	// Name is the value DSM stores, such as "Athens".
	Name string
	// Display is the label DSM shows, with the offset.
	Display string
	// Offset is the offset from UTC in seconds.
	Offset int64
}

// ListZones returns the time zones DSM offers, in DSM's order. Every zone
// must have a name.
func ListZones(ctx context.Context, c *client.Client) ([]Zone, error) {
	var top dsm.Object
	if err := c.Call(ctx, MethodNTPListZone, client.Params{}, &top); err != nil {
		return nil, err
	}

	raw, ok := top["zonedata"]
	if !ok {
		raw = json.RawMessage("null")
	}

	items, err := dsm.DecodeArray(MethodNTPListZone, raw)
	if err != nil {
		return nil, err
	}

	zones := make([]Zone, 0, len(items))

	for _, o := range items {
		name := o.String("value")
		if name == nil || *name == "" {
			return nil, &client.UnexpectedReplyError{API: apiNTP, Method: MethodNTPListZone.Name, What: "a time zone lacks its value"}
		}

		z := Zone{Name: *name}
		if d := o.String("display"); d != nil {
			z.Display = *d
		}

		if n := o.Int("offset"); n != nil {
			z.Offset = *n
		}

		zones = append(zones, z)
	}

	return zones, nil
}

// Format is the date and time format DSM shows. A nil field is one DSM did not
// return; SetFormat refuses it.
type Format struct {
	Date *string
	Time *string
}

// GetFormat reads the date and time formats.
func GetFormat(ctx context.Context, c *client.Client) (Format, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodFormatGet, client.Params{}, &o); err != nil {
		return Format{}, err
	}

	return Format{Date: o.String("date_format"), Time: o.String("time_format")}, nil
}

// Language is the language setting group. A nil field is one DSM did not
// return; SetLanguage refuses it.
type Language struct {
	// Display is the language of DSM's interface; "def" follows the
	// browser.
	Display *string
	// Notification is the language of notifications.
	Notification *string
	// Codepage is the code page for file names of non-Unicode clients.
	Codepage *string
}

// GetLanguage reads the languages and code page.
func GetLanguage(ctx context.Context, c *client.Client) (Language, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodLanguageGet, client.Params{}, &o); err != nil {
		return Language{}, err
	}

	return Language{Display: o.String("language"), Notification: o.String("maillang"), Codepage: o.String("codepage")}, nil
}

// GetTimeServer reads whether DSM serves time to other devices.
func GetTimeServer(ctx context.Context, c *client.Client) (*bool, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodServerGet, client.Params{}, &o); err != nil {
		return nil, err
	}

	return o.Bool("enable"), nil
}
