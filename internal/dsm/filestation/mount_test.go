package filestation_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// mountListClient is a client of a fake whose Mount.List answers data.
func mountListClient(t *testing.T, data string) *client.Client {
	t.Helper()

	f := dsmfake.New(t)
	fake := f.Server.Config.Handler

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.PostFormValue("api") != filestation.MethodMountList.API {
			fake.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"success": true, "data": `+data+`}`)
	}))
	t.Cleanup(srv.Close)

	c, err := client.New(client.Config{Endpoint: srv.URL, Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// Whoever decides that nothing is mounted in a folder reads both lists whole;
// whoever asks about images alone is not stopped by the remote list.
func TestListMountsRefusesAListItCannotRead(t *testing.T) {
	t.Parallel()

	const image = `{"mount_point": "/volume1/s/mnt", "source": "/volume1/s/a.iso", "auto_mount": "no"}`

	for _, tc := range []struct {
		name, data string
		// all and iso are the errors of ListMounts and ListISOMounts.
		all, iso string
	}{
		{"both lists", `{"isoList": [` + image + `], "remoteList": [{"mount_point": "/volume1/s/r"}]}`, "", ""},
		{"no iso list", `{"remoteList": []}`, "lacks its isoList", "lacks its isoList"},
		{"no remote list", `{"isoList": [` + image + `]}`, "lacks its remoteList", ""},
		{"iso entry without a mount point", `{"isoList": [{"source": "/volume1/s/a.iso"}], "remoteList": []}`, "in its isoList lacks its mount point", "in its isoList lacks its mount point"},
		{"remote entry without a mount point", `{"isoList": [` + image + `], "remoteList": [{"type": "cifs"}]}`, "in its remoteList lacks its mount point", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			c := mountListClient(t, tc.data)

			for _, list := range []struct {
				name string
				call func(context.Context, *client.Client) (filestation.Mounts, error)
				want string
			}{
				{"ListMounts", filestation.ListMounts, tc.all},
				{"ListISOMounts", filestation.ListISOMounts, tc.iso},
			} {
				mounts, err := list.call(context.Background(), c)

				if list.want != "" {
					var unexpected *client.UnexpectedReplyError
					if !errors.As(err, &unexpected) || !strings.Contains(err.Error(), list.want) {
						t.Errorf("%s: got %v, want an UnexpectedReplyError with %q", list.name, err, list.want)
					}

					continue
				}

				if err != nil {
					t.Errorf("%s: %v", list.name, err)
					continue
				}

				if m, found := mounts.FindISO("/volume1/s/mnt"); !found || m.Source != "/volume1/s/a.iso" {
					t.Errorf("%s: got %+v, %v for the image's mount point", list.name, m, found)
				}
			}
		})
	}
}

func TestNASPath(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		volumePath, want string
		ok               bool
	}{
		{"/volume1/s/a.iso", "/s/a.iso", true},
		{"/volumeUSB1/usbshare/a.iso", "/usbshare/a.iso", true},
		{"/volume/s/a.iso", "", false},
		{"/volume1", "", false},
		{"/var/a.iso", "", false},
		{"", "", false},
	} {
		if p, ok := filestation.NASPath(tc.volumePath); ok != tc.ok || (ok && p != tc.want) {
			t.Errorf("NASPath(%q) = %q, %v; want %q, %v", tc.volumePath, p, ok, tc.want, tc.ok)
		}
	}

	// A shared folder is no image's path.
	if _, ok := filestation.NASPath("/volume1/s"); ok {
		t.Error("NASPath takes a shared folder for a managed path")
	}
}
