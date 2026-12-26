package region

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmregion "github.com/emberstack/terraform-provider-synology/internal/dsm/region"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// What the configuration sets completes a reply that lacks it; what neither
// has stops the write. No case gets as far as asking DSM for its time zones.
func TestPreflightIncompleteReply(t *testing.T) {
	t.Parallel()

	timeOf := func(mode, server *string) settingsgroup.Values {
		zone, date, clock := "Athens", "m/d/Y", "H:i"
		v := settingsgroup.Values{}
		settingsgroup.SetSnapshot(v, dsmregion.Time{Mode: mode, Server: server, Timezone: &zone, DateFormat: &date, TimeFormat: &clock})

		return v
	}

	ntp, manual, server := dsmregion.ModeNTP, "manual", "time.google.com"
	noCodepage := settingsgroup.Values{"language": "def", "notification_language": "enu", "date_format": "m/d/Y", "time_format": "H:i"}

	for name, tc := range map[string]struct {
		preflight        func(context.Context, *client.Client, settingsgroup.Values, settingsgroup.Values) error
		current, changed settingsgroup.Values
		refusal          string
	}{
		"time, server configured": {
			preflight: checkTime, current: timeOf(&ntp, nil), changed: settingsgroup.Values{"ntp_server": "pool.ntp.org"},
		},
		"manual time without a server, one configured": {
			preflight: checkTime, current: timeOf(&manual, nil), changed: settingsgroup.Values{"ntp_server": "pool.ntp.org"},
		},
		"manual time without a server, none configured": {
			preflight: checkTime, current: timeOf(&manual, nil), changed: settingsgroup.Values{"timezone": "Helsinki"}, refusal: "DSM keeps time manually",
		},
		"time without its mode, server configured": {
			preflight: checkTime, current: timeOf(nil, &server), changed: settingsgroup.Values{"ntp_server": "pool.ntp.org"}, refusal: "lacks enable_ntp;",
		},
		"code page configured": {
			preflight: checkRegion, current: noCodepage, changed: settingsgroup.Values{"codepage": "fre"},
		},
		"code page not configured": {
			preflight: checkRegion, current: noCodepage, changed: settingsgroup.Values{"language": "fre"}, refusal: "lacks codepage;",
		},
		"code page missing, only a format changed": {
			preflight: checkRegion, current: noCodepage, changed: settingsgroup.Values{"date_format": "Y-m-d"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := tc.preflight(t.Context(), nil, tc.current, tc.changed)

			switch {
			case tc.refusal == "" && err != nil:
				t.Errorf("refused: %v", err)
			case tc.refusal != "" && (err == nil || !strings.Contains(err.Error(), tc.refusal)):
				t.Errorf("got %v, want a refusal that says %q", err, tc.refusal)
			}
		})
	}
}
