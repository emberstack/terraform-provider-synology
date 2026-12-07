package client_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func guardedClient(t *testing.T, f *dsmfake.Fake) *client.Client {
	t.Helper()

	return newClient(t, client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		WritePrefix:        "tfacc-",
	})
}

func refusedByGuard(err error) bool {
	var requestErr *client.RequestError
	return errors.As(err, &requestErr) && strings.Contains(requestErr.What, "write guard")
}

// With a write prefix set, no write to an object outside the prefix reaches
// DSM, whatever the method.
func TestWriteGuardRefusesOtherNames(t *testing.T) {
	f := dsmfake.New(t)
	f.Groups = []map[string]any{{"name": "production", "gid": 1000, "description": ""}}
	c := guardedClient(t, f)
	ctx := context.Background()

	if err := group.Create(ctx, c, "production-2", ""); !refusedByGuard(err) {
		t.Errorf("create: %v", err)
	}

	if err := group.Set(ctx, c, "production", "changed"); !refusedByGuard(err) {
		t.Errorf("set: %v", err)
	}

	if err := group.Delete(ctx, c, "production"); !refusedByGuard(err) {
		t.Errorf("delete: %v", err)
	}

	err := c.Call(ctx, group.MethodDelete, client.Params{"name": []string{"tfacc-one", "production"}}, nil)
	if !refusedByGuard(err) {
		t.Errorf("delete of a mixed list: %v", err)
	}

	for _, method := range []string{"create", "set", "delete"} {
		if n := f.Calls("SYNO.Core.Group." + method); n != 0 {
			t.Errorf("%d %s requests reached DSM", n, method)
		}
	}

	if f.Group("production") == nil {
		t.Fatal("the production group was touched")
	}
}

func TestWriteGuardFailsClosed(t *testing.T) {
	f := dsmfake.New(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	untargeted := client.Method{API: "SYNO.Core.Group", Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite}
	if err := c.Call(ctx, untargeted, client.Params{"name": "tfacc-x"}, nil); !refusedByGuard(err) {
		t.Errorf("write without a target parameter: %v", err)
	}

	if err := c.Call(ctx, group.MethodCreate, client.Params{"description": "x"}, nil); !refusedByGuard(err) {
		t.Errorf("write without the target value: %v", err)
	}

	if err := c.Call(ctx, group.MethodDelete, client.Params{"name": []string{}}, nil); !refusedByGuard(err) {
		t.Errorf("write with an empty target list: %v", err)
	}
}

// Path targets are checked by the shared folder they lie in, and must be
// clean absolute paths deep enough for the method; leaf names must be single
// segments. None of these reaches DSM.
func TestWriteGuardChecksPaths(t *testing.T) {
	f := dsmfake.New(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	refused := map[string]struct {
		m client.Method
		p client.Params
	}{
		"relative path":              {filestation.MethodDelete, client.Params{"path": []string{"tfacc-a/b"}}},
		"dot-dot":                    {filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a/../production/b"}}},
		"unclean":                    {filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a//b"}}},
		"trailing slash":             {filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a/b/"}}},
		"backslash":                  {filestation.MethodDelete, client.Params{"path": []string{`/tfacc-a/b\c`}}},
		"shared folder root":         {filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a"}}},
		"other shared folder":        {filestation.MethodDelete, client.Params{"path": []string{"/production/tfacc-b"}}},
		"one path of two outside":    {filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a/b", "/production/b"}}},
		"upload outside":             {filestation.MethodUpload, client.Params{"path": "/production"}},
		"leaf with a slash":          {filestation.MethodCreateFolder, client.Params{"folder_path": []string{"/tfacc-a"}, "name": []string{"x/../../production"}}},
		"leaf dot-dot":               {filestation.MethodCreateFolder, client.Params{"folder_path": []string{"/tfacc-a"}, "name": []string{".."}}},
		"leaf missing":               {filestation.MethodCreateFolder, client.Params{"folder_path": []string{"/tfacc-a"}}},
		"folder under other share":   {filestation.MethodCreateFolder, client.Params{"folder_path": []string{"/production"}, "name": []string{"tfacc-x"}}},
		"upload without destination": {filestation.MethodUpload, client.Params{"overwrite": false}},
	}

	for label, tc := range refused {
		var err error
		if tc.m.API == filestation.MethodUpload.API {
			err = c.CallUpload(ctx, tc.m, tc.p, "x.txt", []byte("x"), nil)
		} else {
			err = c.Call(ctx, tc.m, tc.p, nil)
		}

		if !refusedByGuard(err) {
			t.Errorf("%s: %v", label, err)
		}
	}

	// An upload's file name is checked with or without the guard.
	for _, name := range []string{"", ".", "..", "a/b", `a\b`, "a\x00b"} {
		if err := c.CallUpload(ctx, filestation.MethodUpload, client.Params{"path": "/tfacc-a"}, name, []byte("x"), nil); err == nil {
			t.Errorf("upload named %q was not refused", name)
		}
	}

	if n := f.Logins(); n != 0 {
		t.Errorf("%d logins happened; a refused write must not reach DSM", n)
	}

	// Inside a prefixed shared folder, the guard lets writes through.
	err := c.Call(ctx, filestation.MethodDelete, client.Params{"path": []string{"/tfacc-a/b"}, "recursive": false}, nil)
	if refusedByGuard(err) {
		t.Errorf("a path inside a prefixed shared folder was refused: %v", err)
	}
}

func TestWriteGuardAllowsPrefixedNamesAndReads(t *testing.T) {
	f := dsmfake.New(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	if err := group.Create(ctx, c, "tfacc-allowed", "x"); err != nil {
		t.Fatalf("create of a prefixed name: %v", err)
	}

	if _, err := group.List(ctx, c); err != nil {
		t.Fatalf("reads must not be guarded: %v", err)
	}

	if err := group.Delete(ctx, c, "tfacc-allowed"); err != nil {
		t.Fatalf("delete of a prefixed name: %v", err)
	}
}
