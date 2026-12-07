package region

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// SetTime sets the time zone and the NTP server, in NTP mode. DSM wants the
// whole form, so the date and time formats travel along; read them under Lock
// right before. It never sends the clock, and never manual mode.
func SetTime(ctx context.Context, c *client.Client, timezone, server, dateFormat, timeFormat string) error {
	return c.Call(ctx, MethodNTPSet, client.Params{
		"enable_ntp":  ModeNTP,
		"server":      server,
		"timezone":    timezone,
		"date_format": dateFormat,
		"time_format": timeFormat,
	}, nil)
}

// SetFormat writes both formats: the fields of f that are set, the others
// from current. DSM answers CodeBadParameter to a set with one format.
func SetFormat(ctx context.Context, c *client.Client, f, current Format) error {
	return c.Call(ctx, MethodFormatSet, client.Params{
		"date_format": deref(first(f.Date, current.Date)),
		"time_format": deref(first(f.Time, current.Time)),
	}, nil)
}

// SetLanguage writes the whole group: the fields of l that are set, the
// others from current.
func SetLanguage(ctx context.Context, c *client.Client, l, current Language) error {
	return c.Call(ctx, MethodLanguageSet, client.Params{
		"language": deref(first(l.Display, current.Display)),
		"maillang": deref(first(l.Notification, current.Notification)),
		"codepage": deref(first(l.Codepage, current.Codepage)),
	}, nil)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func first(a, b *string) *string {
	if a != nil {
		return a
	}

	return b
}

// SetTimeServer turns DSM's NTP service for other devices on or off.
func SetTimeServer(ctx context.Context, c *client.Client, enabled bool) error {
	return c.Call(ctx, MethodServerSet, client.Params{"enable": enabled}, nil)
}
