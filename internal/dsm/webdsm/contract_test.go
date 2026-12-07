package webdsm_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func ptr[T any](v T) *T { return &v }

// contract is how DSM's web service APIs answer the calls the provider
// makes. With settings, it sets the external access address and puts the
// one it found back.
func contract(t *testing.T, c *client.Client, token string, settings bool) {
	t.Helper()

	ctx := context.Background()

	web, err := webdsm.GetWeb(ctx, c)
	if err != nil || web.HTTPPort == 0 || web.HTTPSPort == 0 || web.HTTPPort == web.HTTPSPort {
		t.Fatalf("get web = %+v, %v", web, err)
	}

	before, err := webdsm.GetExternal(ctx, c)
	if err != nil {
		t.Fatalf("get external: %v", err)
	}

	if !settings {
		return
	}

	if unrestorable(before) {
		t.Skip("DSM's external access hostname is set and lacks the write prefix, so the write guard would refuse to put it back after the test")
	}

	t.Cleanup(func() {
		if err := webdsm.SetExternal(ctx, c, before); err != nil {
			t.Errorf("restore external access: %v", err)
		}
	})

	want := webdsm.External{Hostname: dsmtest.Prefix + token + ".example.com", HTTPPort: ptr[int64](15000), HTTPSPort: ptr[int64](15001)}
	if err := webdsm.SetExternal(ctx, c, want); err != nil {
		t.Fatalf("set external: %v", err)
	}

	got, err := webdsm.GetExternal(ctx, c)
	if err != nil || got.Hostname != want.Hostname || got.HTTPPort == nil || *got.HTTPPort != 15000 || got.HTTPSPort == nil || *got.HTTPSPort != 15001 {
		t.Errorf("after set, external = %+v, %v", got, err)
	}

	// Null ports clear them; get then leaves them out.
	if err := webdsm.SetExternal(ctx, c, webdsm.External{Hostname: want.Hostname}); err != nil {
		t.Fatalf("set external without ports: %v", err)
	}

	if got, err := webdsm.GetExternal(ctx, c); err != nil || got.HTTPPort != nil || got.HTTPSPort != nil {
		t.Errorf("after clearing the ports, external = %+v, %v", got, err)
	}
}

// unrestorable reports an external access address the guarded client cannot
// write back: a hostname without the write prefix. A test that changes the
// address is skipped on such a DSM rather than leave its own behind.
func unrestorable(e webdsm.External) bool {
	return e.Hostname != "" && !strings.HasPrefix(e.Hostname, dsmtest.Prefix)
}

// On a DSM whose external hostname is a real one, the contract skips its
// writes instead of failing to restore the hostname.
func TestWebDSMContractSkipsAnUnrestorableHostname(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetExternalAccess("nas.example.com", 0, 0)
	c, _ := dsmtest.FakeClient(t, f)

	skipped := false

	t.Run("contract", func(t *testing.T) {
		defer func() { skipped = t.Skipped() }()

		contract(t, c, "fake", true)
	})

	if !skipped {
		t.Error("the contract did not skip its writes")
	}

	if got := f.ExternalAccess()["hostname"]; got != "nas.example.com" {
		t.Errorf("the external hostname is %v after the test", got)
	}
}

func TestWebDSMContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", true)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Web.DSM")
}

func TestAccWebDSMContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t)

	contract(t, c, token, true)
}
