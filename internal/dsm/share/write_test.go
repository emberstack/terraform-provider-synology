package share_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestSetRefusalNamesCopyOnWrite: DSM answers compression on a shared folder
// without copy-on-write with its generic 3300; the error names that cause, not
// only a long description.
func TestSetRefusalNamesCopyOnWrite(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()
	on, off := true, false

	name := dsmtest.Prefix + "nocow"
	if err := share.Create(ctx, c, name, share.Settings{Volume: "/volume1", RecycleBin: true, CopyOnWrite: &off}); err != nil {
		t.Fatalf("create: %v", err)
	}

	err := share.Set(ctx, c, name, share.Settings{Volume: "/volume1", RecycleBin: true, Compression: &on})
	if client.ErrorCode(err) != share.CodeRefused || !strings.Contains(err.Error(), "compression on a shared folder without copy-on-write") {
		t.Errorf("set of compression without copy-on-write answered %v, want code %d naming copy-on-write", err, share.CodeRefused)
	}
}

// TestMatchesTakesAnAbsentSettingAsOff: a btrfs setting DSM does not report
// matches off, 0 and nothing else; a hidden-entries setting it does not report
// matches neither value.
func TestMatchesTakesAnAbsentSettingAsOff(t *testing.T) {
	t.Parallel()

	on, off, none, some := true, false, int64(0), int64(10)
	text, volume := "", "/volume1"
	reported := share.Share{Volume: &volume, Description: &text, Hidden: &off, RecycleBin: &off, RecycleBinAdminOnly: &off}

	for name, c := range map[string]struct {
		settings share.Settings
		want     bool
	}{
		"nothing set":         {share.Settings{}, true},
		"copy-on-write off":   {share.Settings{CopyOnWrite: &off}, true},
		"copy-on-write on":    {share.Settings{CopyOnWrite: &on}, false},
		"compression off":     {share.Settings{Compression: &off}, true},
		"compression on":      {share.Settings{Compression: &on}, false},
		"no quota":            {share.Settings{QuotaMB: &none}, true},
		"a quota":             {share.Settings{QuotaMB: &some}, false},
		"hide unreadable off": {share.Settings{HideUnreadable: &off}, false},
	} {
		c.settings.Volume = volume
		if got := c.settings.Matches(reported); got != c.want {
			t.Errorf("%s: matches = %v, want %v", name, got, c.want)
		}
	}
}
