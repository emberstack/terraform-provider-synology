// Package region holds synology_time, synology_time_zones, synology_region
// and synology_time_server: Control Panel > Regional Options.
package region

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// timeBudget bounds how long the read-back of a time change waits for DSM to
// show it; a time change may take DSM longer than other writes.
const timeBudget = 60 * time.Second

// Family registers this package's resources and data sources with the
// provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewRegionResource,
		NewTimeResource,
		NewTimeServerResource,
	},
	DataSources: []func() datasource.DataSource{
		NewTimeZonesDataSource,
	},
}

// NewTimeResource returns the synology_time resource.
func NewTimeResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "time",
		Group:    "time",
		Kind:     "time settings",
		Description: "The time zone and the NTP server DSM sets its clock from (Control Panel > Regional Options > Time). " +
			"The provider always uses NTP mode and never sets the clock by hand; DSM keeps one NTP server. " +
			"On a DSM that keeps time by hand, an apply that does not set `ntp_server` is refused before anything is sent. " +
			"A time zone change shifts every schedule on the DSM.",
		Lock:   dsmregion.Lock,
		Budget: timeBudget,
		Settings: []settingsgroup.Setting{
			{Name: "timezone", Kind: settingsgroup.String, Description: "The time zone, as DSM names it, such as `Athens` or `Pacific`: one of the `name`s `synology_time_zones` lists. " +
				"A changed zone is checked against DSM's list at apply time, before the write, not at plan time."},
			{Name: "ntp_server", Kind: settingsgroup.String, Description: "The NTP server, a host name or an address, such as `pool.ntp.org`. DSM keeps one server. " +
				"Null while DSM keeps time by hand; configuring it switches DSM to NTP, also when it is the server DSM still stores."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			t, err := dsmregion.GetTime(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "timezone", t.Timezone)

			// While DSM keeps time by hand it sets its clock from no server,
			// whatever server it still stores: ntp_server reads as null then,
			// so a configured server plans the switch to NTP.
			if t.Mode == nil || *t.Mode == dsmregion.ModeNTP {
				settingsgroup.StringValue(v, "ntp_server", t.Server)
			}

			if t.Mode != nil {
				v["mode"] = *t.Mode
			}

			return v, nil
		},
		Check: func(current, want settingsgroup.Values) error {
			if mode, _ := current["mode"].(string); mode != dsmregion.ModeNTP && settingsgroup.StringOf(want, "ntp_server") == nil {
				return kit.Problemf("DSM keeps time manually; configure ntp_server to switch it to NTP, or change the time zone in DSM")
			}

			return nil
		},
		Send: sendTime,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if s := settingsgroup.StringOf(want, "ntp_server"); s != nil && (*s == "" || strings.ContainsAny(*s, ", \t")) {
				diags.AddAttributeError(path.Root("ntp_server"), "Invalid NTP server", "ntp_server must be one host name or address: DSM keeps one server.")
			}
		},
	})
}

// sendTime sends DSM's whole time form: the configured zone and server, and
// the date and time formats DSM has now, read under the lock.
func sendTime(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
	now, err := dsmregion.GetTime(ctx, c)
	if err != nil {
		return err
	}

	if now.DateFormat == nil || now.TimeFormat == nil || now.Timezone == nil {
		return &client.UnexpectedReplyError{API: dsmregion.MethodNTPGet.API, Method: dsmregion.MethodNTPGet.Name, What: "the reply lacks the time zone or formats"}
	}

	timezone, server := *now.Timezone, ""
	if now.Server != nil {
		server = *now.Server
	}

	if tz := settingsgroup.StringOf(changed, "timezone"); tz != nil {
		zones, err := dsmregion.ListZones(ctx, c)
		if err != nil {
			return err
		}

		if !slices.ContainsFunc(zones, func(z dsmregion.Zone) bool { return z.Name == *tz }) {
			return kit.Problemf("DSM has no time zone %q; synology_time_zones lists the names it has", *tz)
		}

		timezone = *tz
	}

	if s := settingsgroup.StringOf(changed, "ntp_server"); s != nil {
		server = *s
	}

	return dsmregion.SetTime(ctx, c, timezone, server, *now.DateFormat, *now.TimeFormat)
}

// NewRegionResource returns the synology_region resource.
func NewRegionResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "region",
		Group:       "region",
		Kind:        "regional options",
		Description: "Languages, code page and date and time formats (Control Panel > Regional Options > Language and Time).",
		Lock:        dsmregion.Lock,
		Settings: []settingsgroup.Setting{
			{Name: "language", Kind: settingsgroup.String, Description: "The language of DSM's interface, as DSM names it, such as `enu`; `def` follows the browser."},
			{Name: "notification_language", Kind: settingsgroup.String, Description: "The language of notifications, such as `enu`."},
			{Name: "codepage", Kind: settingsgroup.String, Description: "The code page DSM uses for file names from clients without Unicode, such as `enu`."},
			{Name: "date_format", Kind: settingsgroup.String, Description: "The date format, in PHP notation, such as `Y-m-d` or `m/d/Y`."},
			{Name: "time_format", Kind: settingsgroup.String, Description: "The time format, in PHP notation, such as `H:i` (24 hours) or `h:i A`."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			l, err := dsmregion.GetLanguage(ctx, c)
			if err != nil {
				return nil, err
			}

			f, err := dsmregion.GetFormat(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "language", l.Display)
			settingsgroup.StringValue(v, "notification_language", l.Notification)
			settingsgroup.StringValue(v, "codepage", l.Codepage)
			settingsgroup.StringValue(v, "date_format", f.Date)
			settingsgroup.StringValue(v, "time_format", f.Time)

			return v, nil
		},
		// Each API is written whole, completed from current, and only when
		// one of its settings changed.
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
			l := dsmregion.Language{Display: settingsgroup.StringOf(changed, "language"), Notification: settingsgroup.StringOf(changed, "notification_language"), Codepage: settingsgroup.StringOf(changed, "codepage")}
			if l.Display != nil || l.Notification != nil || l.Codepage != nil {
				now := dsmregion.Language{Display: settingsgroup.StringOf(current, "language"), Notification: settingsgroup.StringOf(current, "notification_language"), Codepage: settingsgroup.StringOf(current, "codepage")}
				if err := dsmregion.SetLanguage(ctx, c, l, now); err != nil {
					return err
				}
			}

			f := dsmregion.Format{Date: settingsgroup.StringOf(changed, "date_format"), Time: settingsgroup.StringOf(changed, "time_format")}
			if f.Date != nil || f.Time != nil {
				return dsmregion.SetFormat(ctx, c, f, dsmregion.Format{Date: settingsgroup.StringOf(current, "date_format"), Time: settingsgroup.StringOf(current, "time_format")})
			}

			return nil
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			for name, v := range want {
				if s, _ := v.(string); s == "" {
					diags.AddAttributeError(path.Root(name), "Empty "+name, name+" must not be empty.")
				}
			}
		},
	})
}

// NewTimeServerResource returns the synology_time_server resource.
func NewTimeServerResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "time_server",
		Group:       "time_server",
		Kind:        "NTP service",
		Description: "DSM as an NTP server for other devices (Control Panel > Regional Options > NTP Service).",
		Settings: []settingsgroup.Setting{
			{Name: "enabled", Kind: settingsgroup.Bool, Description: "Whether DSM serves time to other devices over NTP (UDP port 123)."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			enabled, err := dsmregion.GetTimeServer(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "enabled", enabled)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmregion.SetTimeServer(ctx, c, *settingsgroup.BoolOf(changed, "enabled"))
		},
	})
}
