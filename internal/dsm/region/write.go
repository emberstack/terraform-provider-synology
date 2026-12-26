package region

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// whole is why a set by m, which DSM takes only whole, must not be sent with
// fields, or nil: a field DSM's reply lacked would be overwritten with a value
// nobody read.
func whole(m client.Method, fields map[string]*string) error {
	var missing []string

	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if fields[key] == nil {
			missing = append(missing, key)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return &client.RequestError{API: m.API, Method: m.Name,
		What: "DSM takes these settings only whole, but its reply lacks " + strings.Join(missing, ", ") + "; nothing was sent"}
}

// Check is why SetTime refuses t, or nil. A reply without the mode counts too:
// the set turns NTP on, and DSM may be keeping time by hand.
func (t Time) Check() error {
	return whole(MethodNTPSet, map[string]*string{
		"enable_ntp": t.Mode, "server": t.Server, "timezone": t.Timezone, "date_format": t.DateFormat, "time_format": t.TimeFormat,
	})
}

// SetTime sets the time zone and the NTP server, and turns NTP on whatever
// t.Mode says. DSM wants the whole form, so the date and time formats travel
// along; read them under Lock right before. It never sends the clock, and
// never manual mode.
func SetTime(ctx context.Context, c *client.Client, t Time) error {
	if err := t.Check(); err != nil {
		return err
	}

	return c.Call(ctx, MethodNTPSet, client.Params{
		"enable_ntp":  ModeNTP,
		"server":      *t.Server,
		"timezone":    *t.Timezone,
		"date_format": *t.DateFormat,
		"time_format": *t.TimeFormat,
	}, nil)
}

// Check is why SetFormat refuses f, or nil.
func (f Format) Check() error {
	return whole(MethodFormatSet, map[string]*string{"date_format": f.Date, "time_format": f.Time})
}

// SetFormat writes both formats: DSM answers CodeBadParameter to a set with
// one.
func SetFormat(ctx context.Context, c *client.Client, f Format) error {
	if err := f.Check(); err != nil {
		return err
	}

	return c.Call(ctx, MethodFormatSet, client.Params{"date_format": *f.Date, "time_format": *f.Time}, nil)
}

// Check is why SetLanguage refuses l, or nil.
func (l Language) Check() error {
	return whole(MethodLanguageSet, map[string]*string{"language": l.Display, "maillang": l.Notification, "codepage": l.Codepage})
}

// SetLanguage writes the whole group.
func SetLanguage(ctx context.Context, c *client.Client, l Language) error {
	if err := l.Check(); err != nil {
		return err
	}

	return c.Call(ctx, MethodLanguageSet, client.Params{"language": *l.Display, "maillang": *l.Notification, "codepage": *l.Codepage}, nil)
}

// SetTimeServer turns DSM's NTP service for other devices on or off.
func SetTimeServer(ctx context.Context, c *client.Client, enabled bool) error {
	return c.Call(ctx, MethodServerSet, client.Params{"enable": enabled}, nil)
}
