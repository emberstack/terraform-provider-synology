package region

import (
	"context"
	"slices"
	"strings"
	"time"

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

// NewTimeResource returns the synology_time resource.
func NewTimeResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "time",
		Group:    "time",
		Kind:     "time settings",
		Description: "The time zone and the NTP server DSM sets its clock from (Control Panel > Regional Options > Time). " +
			"The provider always uses NTP mode and never sets the clock by hand; DSM keeps one NTP server. " +
			"On a DSM that keeps time by hand, a change of the time zone without `ntp_server` is refused before anything is sent, " +
			"because the write would switch DSM to NTP. " +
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
			settingsgroup.SetSnapshot(v, t)
			settingsgroup.StringValue(v, "timezone", t.Timezone)

			// While DSM keeps time by hand it sets its clock from no server,
			// whatever server it still stores: ntp_server reads as null then,
			// so a configured server plans the switch to NTP. A reply without
			// the mode shows the server.
			if t.Mode == nil || *t.Mode == dsmregion.ModeNTP {
				settingsgroup.StringValue(v, "ntp_server", t.Server)
			}

			return v, nil
		},
		Preflight: checkTime,
		Send:      sendTime,
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if s := settingsgroup.StringOf(want, "ntp_server"); s != nil && (*s == "" || strings.ContainsAny(*s, ", \t")) {
				diags.AddAttributeError(path.Root("ntp_server"), "Invalid NTP server", "ntp_server must be one host name or address: DSM keeps one server.")
			}
		},
	})
}

// checkTime refuses a write that would switch DSM to NTP unasked, one DSM's
// reply lacks part of the form for, and a changed time zone DSM does not list.
// Every write turns NTP on, which only a configured server asks for: in manual
// mode ntp_server reads as null, so a configured one is a change then.
func checkTime(ctx context.Context, c *client.Client, current, changed settingsgroup.Values) error {
	form := timeForm(current, changed)
	if form.Mode != nil && *form.Mode != dsmregion.ModeNTP && settingsgroup.StringOf(changed, "ntp_server") == nil {
		return kit.Problemf("DSM keeps time manually; configure ntp_server to switch it to NTP, or change the time zone in DSM")
	}

	if err := form.Check(); err != nil {
		return err
	}

	tz := settingsgroup.StringOf(changed, "timezone")
	if tz == nil {
		return nil
	}

	// DSM refuses another zone (5705).
	zones, err := dsmregion.ListZones(ctx, c)
	if err != nil {
		return err
	}

	if !slices.ContainsFunc(zones, func(z dsmregion.Zone) bool { return z.Name == *tz }) {
		return kit.Problemf("DSM has no time zone %q; synology_time_zones lists the names it has", *tz)
	}

	return nil
}

// timeForm is DSM's whole time form: what DSM has, read under the same lock,
// with the changed zone and server in place.
func timeForm(current, changed settingsgroup.Values) dsmregion.Time {
	t := settingsgroup.SnapshotOf[dsmregion.Time](current)

	if tz := settingsgroup.StringOf(changed, "timezone"); tz != nil {
		t.Timezone = tz
	}

	if s := settingsgroup.StringOf(changed, "ntp_server"); s != nil {
		t.Server = s
	}

	return t
}

func sendTime(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
	return dsmregion.SetTime(ctx, c, timeForm(current, changed))
}
