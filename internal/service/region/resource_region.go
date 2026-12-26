package region

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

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
		Preflight: checkRegion,
		Send:      sendRegion,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			for name, v := range want {
				if s, _ := v.(string); s == "" {
					diags.AddAttributeError(path.Root(name), "Empty "+name, name+" must not be empty.")
				}
			}
		},
	})
}

// regionWrites is what a write of changed sends: the languages and the
// formats, each as DSM has them with the changes in place, or nil when none of
// theirs changed.
func regionWrites(current, changed settingsgroup.Values) (*dsmregion.Language, *dsmregion.Format) {
	var (
		language *dsmregion.Language
		format   *dsmregion.Format
	)

	all := settingsgroup.Merged(current, changed)
	differs := func(name string) bool { return settingsgroup.StringOf(changed, name) != nil }

	if differs("language") || differs("notification_language") || differs("codepage") {
		language = &dsmregion.Language{
			Display:      settingsgroup.StringOf(all, "language"),
			Notification: settingsgroup.StringOf(all, "notification_language"),
			Codepage:     settingsgroup.StringOf(all, "codepage"),
		}
	}

	if differs("date_format") || differs("time_format") {
		format = &dsmregion.Format{Date: settingsgroup.StringOf(all, "date_format"), Time: settingsgroup.StringOf(all, "time_format")}
	}

	return language, format
}

// checkRegion refuses a write DSM's reply lacks a setting for, before either
// API is written.
func checkRegion(_ context.Context, _ *client.Client, current, changed settingsgroup.Values) error {
	language, format := regionWrites(current, changed)

	if language != nil {
		if err := language.Check(); err != nil {
			return err
		}
	}

	if format != nil {
		return format.Check()
	}

	return nil
}

// sendRegion writes the languages and the formats, each API whole and only
// when one of its settings changed.
func sendRegion(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	language, format := regionWrites(current, changed)

	if language != nil {
		if err := dsmregion.SetLanguage(ctx, c, *language); err != nil {
			return err
		}
	}

	if format != nil {
		return dsmregion.SetFormat(ctx, c, *format)
	}

	return nil
}
