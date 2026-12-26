package client_test

import (
	"context"
	"errors"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// ReloadAPIs makes the next call fetch DSM's API list again, so an API a
// package added in the same run becomes usable.
func TestReloadAPIs(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := fakeClient(t, f)
	ctx := context.Background()

	m := client.Method{API: "SYNO.Test.Late", Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	var unsupported *client.UnsupportedAPIError
	if err := c.Call(ctx, m, client.Params{}, nil); !errors.As(err, &unsupported) {
		t.Fatalf("before the API exists: %v", err)
	}

	f.AddAPI("SYNO.Test.Late", dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) { return nil, 0 })

	if err := c.Call(ctx, m, client.Params{}, nil); err == nil {
		t.Fatal("the cached API list already had the new API")
	}

	c.ReloadAPIs()

	if err := c.Call(ctx, m, client.Params{}, nil); err != nil {
		t.Fatalf("after ReloadAPIs: %v", err)
	}

	if n := f.Calls("SYNO.API.Info.query"); n != 2 {
		t.Errorf("the API list was fetched %d times, want 2", n)
	}
}
