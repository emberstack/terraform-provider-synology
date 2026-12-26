package client_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const uploadAPI = "SYNO.Test.Upload"

// uploadFake serves uploadAPI and keeps what each upload carried.
func uploadFake(t *testing.T) (*dsmfake.Fake, *[]dsmfake.Request) {
	t.Helper()

	var got []dsmfake.Request

	f := dsmfake.New(t)
	f.AddAPI(uploadAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(_ *dsmfake.Fake, r dsmfake.Request) (any, int) {
			got = append(got, r)
			return map[string]any{"ok": true}, 0
		})

	return f, &got
}

var uploadWrite = client.Method{
	API: uploadAPI, Name: "upload", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
	Checks: []client.Check{{Param: "desc", Is: client.IsName}},
}

// Several named file parts go in the caller's order, after the plain-text
// fields.
func TestUploadFiles(t *testing.T) {
	t.Parallel()

	f, got := uploadFake(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	files := []client.FilePart{
		{Field: "key", Name: "key.pem", Content: []byte("KEY")},
		{Field: "cert", Name: "cert.pem", Content: []byte("CERT")},
		{Field: "inter_cert", Name: "chain.pem", Content: []byte("CHAIN")},
	}
	p := client.Params{"desc": "tfacc-cert", "as_default": false, "id": "", "secret": client.NewSecret("s3")}

	var out struct {
		OK bool `json:"ok"`
	}

	if err := c.CallUploadFiles(ctx, uploadWrite, p, files, &out); err != nil || !out.OK {
		t.Fatalf("upload: %v, %+v", err, out)
	}

	if len(*got) != 1 {
		t.Fatalf("%d uploads arrived, want 1", len(*got))
	}

	first := (*got)[0]

	if want := []string{"as_default", "desc", "id", "secret", "key", "cert", "inter_cert"}; !slices.Equal(first.Order, want) {
		t.Errorf("parts %v, want %v", first.Order, want)
	}

	for i, file := range first.Files {
		if file.Field != files[i].Field || file.Name != files[i].Name || string(file.Content) != string(files[i].Content) {
			t.Errorf("file part %d is %s %s %q", i, file.Field, file.Name, file.Content)
		}
	}

	// Plain text, also for a Secret and a boolean.
	if first.Form.Get("desc") != "tfacc-cert" || first.Form.Get("as_default") != "false" || first.Form.Get("secret") != "s3" {
		t.Errorf("fields arrived as desc=%q as_default=%q secret=%q", first.Form.Get("desc"), first.Form.Get("as_default"), first.Form.Get("secret"))
	}
}

func TestUploadFilesRefusals(t *testing.T) {
	t.Parallel()

	f, got := uploadFake(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	one := func(field, name string) []client.FilePart {
		return []client.FilePart{{Field: field, Name: name, Content: []byte("x")}}
	}
	big := []client.FilePart{
		{Field: "a", Name: "a", Content: make([]byte, client.MaxTransferBytes)},
		{Field: "b", Name: "b", Content: []byte("x")},
	}

	cases := map[string]struct {
		m     client.Method
		p     client.Params
		files []client.FilePart
	}{
		"no file":              {uploadWrite, client.Params{"desc": "tfacc-a"}, nil},
		"reserved field":       {uploadWrite, client.Params{"desc": "tfacc-a"}, one("_sid", "a")},
		"empty field":          {uploadWrite, client.Params{"desc": "tfacc-a"}, one("", "a")},
		"field used twice":     {uploadWrite, client.Params{"desc": "tfacc-a"}, append(one("a", "a"), one("a", "b")...)},
		"field is a parameter": {uploadWrite, client.Params{"desc": "tfacc-a", "key": "x"}, one("key", "a")},
		"file name with path":  {uploadWrite, client.Params{"desc": "tfacc-a"}, one("key", "../a")},
		"too large in all":     {uploadWrite, client.Params{"desc": "tfacc-a"}, big},
		"guard":                {uploadWrite, client.Params{"desc": "production"}, one("key", "a")},
		"nested value":         {uploadWrite, client.Params{"desc": "tfacc-a", "x": []string{"a"}}, one("key", "a")},
		"a read":               {client.Method{API: uploadAPI, Name: "upload", Versions: []int{1}, Kind: client.KindRead}, client.Params{}, one("key", "a")},
	}

	for label, tc := range cases {
		if err := c.CallUploadFiles(ctx, tc.m, tc.p, tc.files, nil); err == nil {
			t.Errorf("%s: not refused", label)
		}
	}

	if len(*got) != 0 {
		t.Errorf("%d refused uploads arrived", len(*got))
	}
}

// A download is file content only when DSM names an attachment; an error
// envelope, a crash page and an oversized body are errors.
func TestCallDownload(t *testing.T) {
	t.Parallel()

	const (
		api        = "SYNO.Test.Download"
		attachment = `attachment; filename="x.txt"`
	)

	isUnexpected := func(err error) bool {
		var unexpected *client.UnexpectedReplyError
		return errors.As(err, &unexpected)
	}

	for name, tc := range map[string]struct {
		status                   int
		contentType, disposition string
		body                     string
		want                     string
		failed                   func(error) bool
	}{
		"file":           {200, "application/octet-stream", attachment, "content", "content", nil},
		"JSON file":      {200, "application/json", attachment, `{"success":false}`, `{"success":false}`, nil},
		"HTML file":      {200, "text/html", attachment, "<html>", "<html>", nil},
		"DSM's refusal":  {200, "application/json", "", `{"success":false,"error":{"code":408}}`, "", func(err error) bool { return client.ErrorCode(err) == 408 }},
		"success reply":  {200, "application/json", "", `{"success":true}`, "", isUnexpected},
		"no attachment":  {200, "text/plain", "", "content", "", isUnexpected},
		"crash page":     {200, "text/html", "", "<html>", "", func(err error) bool { var crash *client.CrashError; return errors.As(err, &crash) }},
		"server error":   {500, "text/plain", attachment, "content", "", func(err error) bool { var status *client.HTTPError; return errors.As(err, &status) }},
		"over the limit": {200, "application/octet-stream", attachment, strings.Repeat("x", 101), "", isUnexpected},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")

				switch r.PostFormValue("api") {
				case "SYNO.API.Info":
					_, _ = w.Write([]byte(`{"success":true,"data":{"SYNO.API.Auth":{"path":"entry.cgi","minVersion":1,"maxVersion":7},` +
						`"` + api + `":{"path":"entry.cgi","minVersion":1,"maxVersion":1,"requestFormat":"JSON"}}}`))
					return
				case "SYNO.API.Auth":
					_, _ = w.Write([]byte(`{"success":true,"data":{"sid":"sid-1","synotoken":"token-1"}}`))
					return
				case api:
				default:
					t.Errorf("a call to %s", r.PostFormValue("api"))
				}

				w.Header().Set("Content-Type", tc.contentType)
				if tc.disposition != "" {
					w.Header().Set("Content-Disposition", tc.disposition)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			c := newClient(t, client.Config{Endpoint: srv.URL, Username: "tf-test", Password: client.NewSecret(canary), InsecureSkipVerify: true})
			m := client.Method{API: api, Name: "download", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

			got, err := c.CallDownload(context.Background(), m, client.Params{"path": "/tfacc-a/x.txt"}, 100)
			if tc.failed != nil {
				if err == nil || !tc.failed(err) || !client.IsSafe(err) {
					t.Fatalf("error = %v (%T)", err, err)
				}

				return
			}

			if err != nil || string(got) != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}
