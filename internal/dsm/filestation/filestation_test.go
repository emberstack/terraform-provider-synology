package filestation_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func fakeClient(t *testing.T) (*dsmfake.Fake, *client.Client) {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "s", "vol_path": "/volume1"}}

	c, err := client.New(client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}

	return f, c
}

// Delete is never recursive: a folder that is not empty stays, contents and
// all, even when the provider's own emptiness check is raced.
func TestDeleteIsNeverRecursive(t *testing.T) {
	f, c := fakeClient(t)
	f.AddFile("/s/app/data.txt", []byte("keep"))

	err := filestation.Delete(context.Background(), c, "/s/app")
	if client.ErrorCode(err) != filestation.CodeDeleteFailed {
		t.Fatalf("delete of a non-empty folder: %v, want DSM code %d", err, filestation.CodeDeleteFailed)
	}

	if got, ok := f.FileContent("/s/app/data.txt"); !ok || string(got) != "keep" {
		t.Fatal("the folder's content was deleted")
	}
}

func TestCheckPath(t *testing.T) {
	for p, ok := range map[string]bool{
		"/s/a": true, "/s/a/b.txt": true, "/s/ü-ñ.txt": true,
		"/s": false, "s/a": false, "/s/a/": false, "/s//a": false, "/s/./a": false, "/s/../t/a": false, `/s/a\b`: false, "/s/a\x00": false, "": false,
	} {
		if got := filestation.CheckPath(p) == ""; got != ok {
			t.Errorf("CheckPath(%q) accepts=%v, want %v", p, got, ok)
		}
	}
}
