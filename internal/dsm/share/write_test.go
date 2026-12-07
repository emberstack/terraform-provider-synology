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
