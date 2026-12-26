package appportal_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func ptr[T any](v T) *T { return &v }

// rule is a tfacc- rule on port 443 of a host nobody resolves.
func rule(token, suffix string) appportal.Rule {
	host := dsmtest.Prefix + token + suffix + ".example.com"

	return appportal.Rule{
		Description:    dsmtest.Prefix + token + suffix,
		Source:         appportal.Endpoint{Protocol: appportal.ProtocolHTTPS, Host: &host, Port: 443},
		Destination:    appportal.Endpoint{Protocol: appportal.ProtocolHTTP, Host: ptr("localhost"), Port: 5000},
		Headers:        []appportal.Header{{Name: "Upgrade", Value: "$http_upgrade"}, {Name: "Connection", Value: "$connection_upgrade"}},
		ConnectTimeout: 60, ReadTimeout: 60, SendTimeout: 60,
		HTTPVersion: appportal.HTTPVersion11,
	}
}

// contract is how the login portal APIs answer the calls the provider makes,
// including the refusals it relies on. With settings, it also changes File
// Station's alias and the portal options, and puts them back.
func contract(t *testing.T, c *client.Client, token string, settings bool) {
	t.Helper()

	ctx := context.Background()

	// Access control profiles: the name is unique; DSM answers 403 for
	// every refusal.
	profile := appportal.Profile{Name: dsmtest.Prefix + token + "-p", Rules: []appportal.AccessRule{{Address: "192.0.2.0/24", Allow: true}, {Address: "", Allow: false}}}
	if err := appportal.CreateProfile(ctx, c, profile); err != nil {
		t.Fatalf("create profile: %v", err)
	}

	if err := appportal.CreateProfile(ctx, c, appportal.Profile{Name: profile.Name, Rules: []appportal.AccessRule{{Address: "192.0.2.1", Allow: true}}}); client.ErrorCode(err) != appportal.CodeProfileRefused {
		t.Errorf("create of a taken profile name answered %v, want code %d", err, appportal.CodeProfileRefused)
	}

	p := findProfile(t, c, profile.Name)
	if len(p.Rules) != 2 || p.Rules[0] != profile.Rules[0] || p.Rules[1] != profile.Rules[1] {
		t.Errorf("profile rules = %+v, want %+v", p.Rules, profile.Rules)
	}

	p.Name = dsmtest.Prefix + token + "-p2"
	p.Rules = []appportal.AccessRule{{Address: "2001:db8::/32", Allow: true}}

	if err := appportal.UpdateProfile(ctx, c, p); err != nil {
		t.Fatalf("update profile: %v", err)
	}

	if got, found, err := appportal.FindProfile(ctx, c, p.UUID); err != nil || !found || got.Name != p.Name || len(got.Rules) != 1 || got.Rules[0] != p.Rules[0] {
		t.Errorf("after update, profile = %+v, %v, %v", got, found, err)
	}

	// Reverse proxy rules: create answers no data; the source finds the
	// rule. DSM compares sources case-sensitively.
	a := rule(token, "-a")
	a.ProfileID = &p.UUID
	a.HSTS = true

	if err := appportal.CreateRule(ctx, c, a); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	got := findRule(t, c, a)
	if got.Description != a.Description || !got.HSTS || dsmtest.Str(got.ProfileID) != p.UUID || len(got.Headers) != 2 ||
		got.Headers[0] != a.Headers[0] || got.Destination.Port != 5000 || dsmtest.Str(got.Destination.Host) != "localhost" ||
		got.HTTPVersion != appportal.HTTPVersion11 || got.InterceptErrors || got.ConnectTimeout != 60 {
		t.Errorf("listed rule = %+v", got)
	}

	for _, tc := range []struct {
		what   string
		change func(*appportal.Rule)
		code   int
	}{
		{"a taken source", func(*appportal.Rule) {}, appportal.CodeSourceTaken},
		{"a header name with a space", func(r *appportal.Rule) { r.Headers = []appportal.Header{{Name: "bad name", Value: "x"}} }, appportal.CodeBadHeaderName},
		{"two headers of one name", func(r *appportal.Rule) {
			r.Headers = []appportal.Header{{Name: "X-A", Value: "1"}, {Name: "x-a", Value: "2"}}
		}, appportal.CodeDuplicateHeader},
		{"an underscore in the source host", func(r *appportal.Rule) { r.Source.Host = ptr(dsmtest.Prefix + token + "-x_y.example.com") }, appportal.CodeBadSource},
		{"a connect timeout of 0", func(r *appportal.Rule) { r.ConnectTimeout = 0 }, appportal.CodeConnectTimeout},
	} {
		r := rule(token, "-a")
		if tc.code != appportal.CodeSourceTaken {
			r = rule(token, "-x")
		}

		tc.change(&r)

		if err := appportal.CreateRule(ctx, c, r); client.ErrorCode(err) != tc.code {
			t.Errorf("create with %s answered %v, want code %d", tc.what, err, tc.code)
		}
	}

	// update writes the listed entry with the edits.
	edited := got
	edited.Description = dsmtest.Prefix + token + "-a2"
	edited.ConnectTimeout, edited.ReadTimeout, edited.SendTimeout = 61, 62, 63
	edited.HTTPVersion = appportal.HTTPVersion10
	edited.InterceptErrors = true
	edited.HSTS = false
	edited.ProfileID = nil
	edited.Headers = []appportal.Header{{Name: "X-A", Value: "1"}}

	if err := appportal.UpdateRule(ctx, c, got, edited); err != nil {
		t.Fatalf("update rule: %v", err)
	}

	after, found, err := appportal.FindRule(ctx, c, got.UUID)
	if err != nil || !found || after.Description != edited.Description || after.ConnectTimeout != 61 || after.ReadTimeout != 62 ||
		after.SendTimeout != 63 || after.HTTPVersion != appportal.HTTPVersion10 || !after.InterceptErrors || after.HSTS ||
		after.ProfileID != nil || len(after.Headers) != 1 || after.Headers[0] != edited.Headers[0] {
		t.Errorf("after update, rule = %+v, %v, %v", after, found, err)
	}

	// A second rule cannot take the first one's source.
	b := rule(token, "-b")
	if err := appportal.CreateRule(ctx, c, b); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	gotB := findRule(t, c, b)
	moved := gotB
	moved.Source.Host = a.Source.Host

	if err := appportal.UpdateRule(ctx, c, gotB, moved); client.ErrorCode(err) != appportal.CodeSourceTaken {
		t.Errorf("update to a taken source answered %v, want code %d", err, appportal.CodeSourceTaken)
	}

	// Descriptions need not be unique, and a source that differs only in case
	// is another source.
	twin := rule(token, "-b")
	twin.Source.Host = ptr(dsmtest.Prefix + token + "-b.EXAMPLE.com")
	twin.ProfileID = &p.UUID

	if err := appportal.CreateRule(ctx, c, twin); err != nil {
		t.Fatalf("create of a rule with another rule's description and its source in another case: %v", err)
	}

	gotTwin := findRule(t, c, twin)
	if gotTwin.UUID == gotB.UUID || gotTwin.Description != gotB.Description {
		t.Errorf("the second rule = %+v, the first = %+v", gotTwin, gotB)
	}

	for _, id := range []string{got.UUID, gotB.UUID} {
		if err := appportal.DeleteRule(ctx, c, id); err != nil {
			t.Errorf("delete rule: %v", err)
		}
	}

	// Deleting a rule that is gone succeeds.
	if err := appportal.DeleteRule(ctx, c, got.UUID); err != nil {
		t.Errorf("delete of a deleted rule: %v", err)
	}

	if _, found, err := appportal.FindRule(ctx, c, got.UUID); err != nil || found {
		t.Errorf("after delete, find = %v, %v", found, err)
	}

	// DSM deletes a profile a rule still uses, and the rule keeps its UUID.
	if err := appportal.DeleteProfile(ctx, c, p.UUID); err != nil {
		t.Errorf("delete profile: %v", err)
	}

	if _, found, err := appportal.FindProfile(ctx, c, p.UUID); err != nil || found {
		t.Errorf("after delete, profile found = %v, %v", found, err)
	}

	if r, found, err := appportal.FindRule(ctx, c, gotTwin.UUID); err != nil || !found || dsmtest.Str(r.ProfileID) != p.UUID {
		t.Errorf("after its profile was deleted, rule = %+v, %v, %v; want profile %s", r, found, err, p.UUID)
	}

	if err := appportal.DeleteRule(ctx, c, gotTwin.UUID); err != nil {
		t.Errorf("delete rule: %v", err)
	}

	apps, err := appportal.Applications(ctx, c)
	if err != nil {
		t.Fatalf("list applications: %v", err)
	}

	var fileStation *appportal.Application

	for i := range apps {
		if apps[i].ID == appportal.FileStationID {
			fileStation = &apps[i]
		}
	}

	if fileStation == nil || fileStation.DisplayName == "" || dsmtest.Str(fileStation.DefaultAlias) == "<nil>" || fileStation.DefaultHTTPSPort == nil {
		t.Fatalf("File Station is not listed with its defaults: %+v", apps)
	}

	if _, err := appportal.GetOptions(ctx, c); err != nil {
		t.Errorf("get options: %v", err)
	}

	if !settings {
		return
	}

	before, err := appportal.GetApplication(ctx, c, appportal.FileStationID)
	if err != nil {
		t.Fatalf("get File Station: %v", err)
	}

	options, err := appportal.GetOptions(ctx, c)
	if err != nil {
		t.Fatalf("get options: %v", err)
	}

	t.Cleanup(func() {
		now, err := appportal.GetApplication(ctx, c, appportal.FileStationID)
		if err == nil {
			err = appportal.SetAlias(ctx, c, now, before.Alias)
		}

		if err != nil {
			t.Errorf("restoring File Station's alias: %v", err)
		}

		if err := appportal.SetOptions(ctx, c, options.ShowTitleBar); err != nil {
			t.Errorf("restoring the portal options: %v", err)
		}
	})

	alias := dsmtest.Prefix + token
	if err := appportal.SetAlias(ctx, c, before, &alias); err != nil {
		t.Fatalf("set alias: %v", err)
	}

	set, err := appportal.GetApplication(ctx, c, appportal.FileStationID)
	if err != nil || dsmtest.Str(set.Alias) != alias {
		t.Errorf("after set, alias = %s, %v", dsmtest.Str(set.Alias), err)
	}

	if err := appportal.SetAlias(ctx, c, set, nil); err != nil {
		t.Fatalf("clear alias: %v", err)
	}

	if cleared, err := appportal.GetApplication(ctx, c, appportal.FileStationID); err != nil || cleared.Alias != nil {
		t.Errorf("after clearing, alias = %s, %v", dsmtest.Str(cleared.Alias), err)
	}

	if err := appportal.SetOptions(ctx, c, !options.ShowTitleBar); err != nil {
		t.Fatalf("set options: %v", err)
	}

	if o, err := appportal.GetOptions(ctx, c); err != nil || o.ShowTitleBar == options.ShowTitleBar {
		t.Errorf("after set, options = %+v, %v", o, err)
	}

	if err := appportal.SetOptions(ctx, c, options.ShowTitleBar); err != nil {
		t.Errorf("restore options: %v", err)
	}
}

func findRule(t *testing.T, c *client.Client, want appportal.Rule) appportal.Rule {
	t.Helper()

	rules, err := appportal.Rules(context.Background(), c)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	for _, r := range rules {
		if r.SameSource(want.Source.Host, want.Source.Port) {
			return r
		}
	}

	t.Fatalf("no rule with source %s:%d", dsmtest.Str(want.Source.Host), want.Source.Port)

	return appportal.Rule{}
}

func findProfile(t *testing.T, c *client.Client, name string) appportal.Profile {
	t.Helper()

	profiles, err := appportal.Profiles(context.Background(), c)
	if err != nil {
		t.Fatalf("list profiles: %v", err)
	}

	for _, p := range profiles {
		if p.Name == name {
			return p
		}
	}

	t.Fatalf("no profile %s", name)

	return appportal.Profile{}
}

func TestAppPortalContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", true)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.AppPortal")
}

// TestAliasChangeSkippedUnlessRestorable: the tests that change File
// Station's alias run only when the write guard lets them put DSM's alias
// back: none, or one that starts with the write prefix.
func TestAliasChangeSkippedUnlessRestorable(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		alias string
		skip  bool
	}{
		"DSM's own alias": {"files", true},
		"no alias":        {"", false},
		"a test's alias":  {dsmtest.Prefix + "x", false},
	} {
		f := dsmfake.New(t)
		if c.alias != "" {
			f.SetAppAlias(appportal.FileStationID, c.alias)
		}

		cl, _ := dsmtest.FakeClient(t, f)

		var skipped bool

		t.Run(name, func(t *testing.T) {
			defer func() { skipped = t.Skipped() }()

			acctest.SkipUnlessAliasRestorable(t, cl)
		})

		if skipped != c.skip {
			t.Errorf("%s: skipped %t, want %t", name, skipped, c.skip)
		}
	}
}

func TestAccAppPortalContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ReverseProxyRules, acctest.AccessControlProfiles)

	contract(t, c, token, false)
}

func TestAccAppPortalSettingsContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.ReverseProxyRules, acctest.AccessControlProfiles)
	acctest.SkipUnlessAliasRestorable(t, c)

	// The snapshot checks that the contract put File Station's alias and the
	// options back.
	acctest.SettingsSnapshot(t,
		func(ctx context.Context) ([2]string, error) {
			a, err := appportal.GetApplication(ctx, c, appportal.FileStationID)
			if err != nil {
				return [2]string{}, err
			}

			o, err := appportal.GetOptions(ctx, c)
			if err != nil {
				return [2]string{}, err
			}

			return [2]string{dsmtest.Str(a.Alias), fmt.Sprint(o.ShowTitleBar)}, nil
		},
		func(ctx context.Context, v [2]string) error {
			a, err := appportal.GetApplication(ctx, c, appportal.FileStationID)
			if err != nil {
				return err
			}

			var alias *string
			if v[0] != "<nil>" {
				alias = &v[0]
			}

			if err := appportal.SetAlias(ctx, c, a, alias); err != nil {
				return err
			}

			return appportal.SetOptions(ctx, c, v[1] == "true")
		})

	contract(t, c, token, true)
}
