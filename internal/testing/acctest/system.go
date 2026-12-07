package acctest

import (
	"context"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	dsmresourcemonitor "github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	dsmuniversalsearch "github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
)

// AlarmMarkers are the thresholds acceptance tests give the alarm rules they
// create. Rules have no name, so a system rule with one of these thresholds is
// taken for a test's: a run killed before its cleanup leaves one, and the
// next run's create of the same rule would be refused as existing.
var AlarmMarkers = []int64{96, 97}

// alarmPrefix names a marked rule for the sweep: Prefix + "alarm-" + its id.
const alarmPrefix = Prefix + "alarm-"

// marked reports whether r carries an alarm marker.
func marked(r dsmresourcemonitor.Rule) bool {
	return r.Type != nil && *r.Type == dsmresourcemonitor.TypeSystem && r.Threshold != nil && slices.Contains(AlarmMarkers, *r.Threshold)
}

// ResourceMonitorAlarms are the alarm rules tests create, found by their
// AlarmMarkers threshold and named alarmPrefix + id.
var ResourceMonitorAlarms = Kind{
	Name: "Resource Monitor alarm rule",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		rules, err := dsmresourcemonitor.ListRules(ctx, c)

		var names []string

		for _, r := range rules {
			if marked(r) {
				names = append(names, alarmPrefix+r.ID)
			}
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		return dsmresourcemonitor.DeleteRules(ctx, c, strings.TrimPrefix(name, alarmPrefix))
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		r, found, err := dsmresourcemonitor.FindRule(ctx, c, strings.TrimPrefix(name, alarmPrefix))
		return found && marked(r), err
	},
}

// CheckWebhookURL fails the test unless raw is a URL no host answers: an
// http or https URL whose host ends in .invalid, as example.invalid does, or
// is an address in a documentation range. Webhook tests run it on every URL
// they configure, so a test can never make DSM call a real service.
func CheckWebhookURL(t testing.TB, raw string) string {
	t.Helper()

	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		t.Fatalf("webhook test URL %q is not an http or https URL", raw)
	}

	host := u.Hostname()
	if strings.HasSuffix(strings.ToLower(host), ".invalid") {
		return raw
	}

	if a, err := netip.ParseAddr(host); err == nil {
		for _, p := range []string{"192.0.2.0/24", "198.51.100.0/24", "203.0.113.0/24", "2001:db8::/32"} {
			if netip.MustParsePrefix(p).Contains(a) {
				return raw
			}
		}
	}

	t.Fatalf("webhook test URL %q names a host that may exist: use a host under example.invalid or a documentation address", raw)

	return raw
}

// NotificationWebhooks are webhook providers (Control Panel > Notification >
// Webhooks), by name.
var NotificationWebhooks = Kind{
	Name: "notification webhook",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		hooks, err := dsmnotification.ListWebhooks(ctx, c)
		names := make([]string, 0, len(hooks))

		for _, h := range hooks {
			names = append(names, h.Name)
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		hooks, err := dsmnotification.ListWebhooks(ctx, c)
		for _, h := range hooks {
			if h.Name == name {
				err = errors.Join(err, dsmnotification.DeleteWebhook(ctx, c, h.ID))
			}
		}

		return err
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		hooks, err := dsmnotification.ListWebhooks(ctx, c)
		for _, h := range hooks {
			if h.Name == name {
				return true, err
			}
		}

		return false, err
	},
}

// NotificationTemplates are notification rule templates, by name.
var NotificationTemplates = Kind{
	Name: "notification rule template",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		list, err := dsmnotification.ListTemplates(ctx, c)
		names := make([]string, 0, len(list))

		for _, t := range list {
			names = append(names, t.Name)
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		list, err := dsmnotification.ListTemplates(ctx, c)
		for _, t := range list {
			if t.Name == name && !t.BuiltIn {
				err = errors.Join(err, dsmnotification.DeleteTemplate(ctx, c, t.ID))
			}
		}

		return err
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		list, err := dsmnotification.ListTemplates(ctx, c)
		for _, t := range list {
			if t.Name == name {
				return true, err
			}
		}

		return false, err
	},
}

// UniversalSearchFolders are Universal Search's indexed folders, by path.
// They live in shared folders: pass this kind to Setup ahead of Shares. A DSM
// without Universal Search has none.
var UniversalSearchFolders = Kind{
	Name: "Universal Search folder",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		folders, err := dsmuniversalsearch.ListFolders(ctx, c)

		var unsupported *client.UnsupportedAPIError
		if errors.As(err, &unsupported) {
			return nil, nil
		}

		names := make([]string, 0, len(folders))
		for _, f := range folders {
			names = append(names, f.Path[1:])
		}

		return names, err
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		return dsmuniversalsearch.DeleteFolders(ctx, c, "/"+name)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmuniversalsearch.FindFolder(ctx, c, "/"+name)
		return found, err
	},
}
