package region_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A reply that lacks a field still reads, with that field nil and the others
// as DSM has them. The sets write whole groups, so they refuse what was read,
// and send nothing: DSM would store a value nobody read.
func TestIncompleteReply(t *testing.T) {
	t.Parallel()

	const (
		ntp      = "SYNO.Core.Region.NTP"
		format   = "SYNO.Core.Region.NTP.DateTimeFormat"
		language = "SYNO.Core.Region.Language"
	)

	// Each reads a group into its fields by DSM's name, and returns the set
	// that sends it back.
	type group func(context.Context, *client.Client) (map[string]*string, func() error, error)

	timeGroup := func(ctx context.Context, c *client.Client) (map[string]*string, func() error, error) {
		v, err := region.GetTime(ctx, c)
		fields := map[string]*string{
			"enable_ntp": v.Mode, "server": v.Server, "timezone": v.Timezone, "date_format": v.DateFormat, "time_format": v.TimeFormat,
		}

		return fields, func() error { return region.SetTime(ctx, c, v) }, err
	}
	formatGroup := func(ctx context.Context, c *client.Client) (map[string]*string, func() error, error) {
		v, err := region.GetFormat(ctx, c)

		return map[string]*string{"date_format": v.Date, "time_format": v.Time}, func() error { return region.SetFormat(ctx, c, v) }, err
	}
	languageGroup := func(ctx context.Context, c *client.Client) (map[string]*string, func() error, error) {
		v, err := region.GetLanguage(ctx, c)

		return map[string]*string{"language": v.Display, "maillang": v.Notification, "codepage": v.Codepage}, func() error { return region.SetLanguage(ctx, c, v) }, err
	}

	for name, tc := range map[string]struct {
		// api answers the group; store is the fake's group that holds it.
		api, store, key string
		read            group
	}{
		"time without its mode":             {ntp, ntp, "enable_ntp", timeGroup},
		"time without its server":           {ntp, ntp, "server", timeGroup},
		"time without its zone":             {ntp, ntp, "timezone", timeGroup},
		"time without the date format":      {ntp, ntp, "date_format", timeGroup},
		"time without the time format":      {ntp, ntp, "time_format", timeGroup},
		"formats without the date format":   {format, ntp, "date_format", formatGroup},
		"formats without the time format":   {format, ntp, "time_format", formatGroup},
		"languages without DSM's":           {language, language, "language", languageGroup},
		"languages without notifications'":  {language, language, "maillang", languageGroup},
		"languages without their code page": {language, language, "codepage", languageGroup},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			c, _ := dsmtest.FakeClient(t, f)
			ctx := context.Background()

			want, _, err := tc.read(ctx, c)
			if err != nil || want[tc.key] == nil {
				t.Fatalf("the whole reply reads %s = %s, %v", tc.key, dsmtest.Str(want[tc.key]), err)
			}

			f.ChangeSetting(tc.store, tc.key, nil)

			got, set, err := tc.read(ctx, c)
			if err != nil {
				t.Fatalf("a reply without %s = %v, want it to read", tc.key, err)
			}

			want[tc.key] = nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("a reply without %s does not read as the whole one with that field nil", tc.key)
			}

			err = set()

			var refused *client.RequestError
			if !errors.As(err, &refused) || !strings.Contains(refused.What, "lacks "+tc.key+";") {
				t.Errorf("sending it back = %v, want a RequestError naming %s", err, tc.key)
			}

			if n := f.Calls(tc.api + ".set"); n != 0 {
				t.Errorf("%d %s.set calls; an incomplete group must not be sent", n, tc.api)
			}
		})
	}
}
