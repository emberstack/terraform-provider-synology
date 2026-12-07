package kit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
)

// mapPrivate is private state in a map.
type mapPrivate map[string][]byte

func (m mapPrivate) GetKey(_ context.Context, key string) ([]byte, diag.Diagnostics) {
	return m[key], nil
}

func (m mapPrivate) SetKey(_ context.Context, key string, value []byte) diag.Diagnostics {
	if value == nil {
		delete(m, key)
	} else {
		m[key] = value
	}

	return nil
}

func TestNASDigest(t *testing.T) {
	a := NASDigest("DS923+", "2150ABC")

	if a != NASDigest("DS923+", "2150ABC") {
		t.Error("the digest of one NAS changes")
	}

	if !isDigest(a) {
		t.Errorf("digest %q is not 64 hex digits", a)
	}

	if strings.Contains(a, "2150ABC") {
		t.Error("the digest holds the serial number")
	}

	for _, other := range [][2]string{{"DS923+", "2150ABD"}, {"DS1522+", "2150ABC"}, {"DS923+2150", "ABC"}} {
		if NASDigest(other[0], other[1]) == a {
			t.Errorf("%v has the same digest as another NAS", other)
		}
	}
}

func TestBindingRoundTrip(t *testing.T) {
	ctx := context.Background()
	p := mapPrivate{}

	if got, diags := readBinding(ctx, p); got != "" || diags.HasError() {
		t.Fatalf("empty private state reads %q, %v", got, diags)
	}

	digest := NASDigest("m", "s")
	if diags := writeBinding(ctx, p, digest); diags.HasError() {
		t.Fatal(diags)
	}

	if got, _ := readBinding(ctx, p); got != digest {
		t.Errorf("read %q, wrote %q", got, digest)
	}

	// Markers keep their own key: clearing them leaves the binding.
	if diags := WriteMarkers(ctx, p, Markers{}); diags.HasError() {
		t.Fatal(diags)
	}

	if got, _ := readBinding(ctx, p); got != digest {
		t.Error("clearing the markers removed the binding")
	}

	if got, diags := readBinding(ctx, nil); got != "" || diags != nil {
		t.Errorf("nil private state reads %q, %v", got, diags)
	}

	if diags := writeBinding(ctx, nil, digest); diags != nil {
		t.Errorf("writing nil private state: %v", diags)
	}
}

func TestUnreadableBinding(t *testing.T) {
	for name, raw := range map[string]string{
		"not json":      `{`,
		"other version": `{"v":2,"nas":"` + NASDigest("m", "s") + `"}`,
		"not a digest":  `{"v":1,"nas":"DS923+ 2150ABC"}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, diags := readBinding(context.Background(), mapPrivate{nasKey: []byte(raw)})
			if got != "" || diags.HasError() || diags.WarningsCount() != 1 {
				t.Errorf("read %q with %v; want none with one warning", got, diags)
			}
		})
	}
}

func TestProviderDataNAS(t *testing.T) {
	ctx := context.Background()

	if digest, err := (&ProviderData{}).nas(ctx); digest != "" || err != nil {
		t.Errorf("no Identify: %q, %v; want the binding off", digest, err)
	}

	calls, fail, serial := 0, true, ""
	p := &ProviderData{Identify: func(context.Context) (string, string, error) {
		calls++
		if fail {
			return "", "", errors.New("unreachable")
		}

		return "DS923+", serial, nil
	}}

	if _, err := p.nas(ctx); err == nil {
		t.Fatal("a failed lookup is not an error")
	}

	fail = false
	if _, err := p.nas(ctx); !errors.Is(err, errNoSerial) {
		t.Fatalf("no serial: %v", err)
	}

	serial = "2150ABC"
	digest, err := p.nas(ctx)

	if err != nil || digest != NASDigest("DS923+", "2150ABC") {
		t.Fatalf("got %q, %v", digest, err)
	}

	if _, err := p.nas(ctx); err != nil || calls != 3 {
		t.Errorf("%d lookups, want 3: failures are tried again, a digest is kept", calls)
	}
}

// stub resources for Bindable.
type (
	bare     struct{}
	complete struct{ bare }
	moving   struct{ complete }
)

func (bare) Metadata(context.Context, resource.MetadataRequest, *resource.MetadataResponse) {}
func (bare) Schema(context.Context, resource.SchemaRequest, *resource.SchemaResponse)       {}
func (bare) Create(context.Context, resource.CreateRequest, *resource.CreateResponse)       {}
func (bare) Read(context.Context, resource.ReadRequest, *resource.ReadResponse)             {}
func (bare) Update(context.Context, resource.UpdateRequest, *resource.UpdateResponse)       {}
func (bare) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse)       {}

func (complete) Configure(context.Context, resource.ConfigureRequest, *resource.ConfigureResponse) {
}

func (complete) ImportState(context.Context, resource.ImportStateRequest, *resource.ImportStateResponse) {
}

func (complete) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{}
}

func (moving) MoveState(context.Context) []resource.StateMover { return nil }

func TestBindable(t *testing.T) {
	if err := Bindable(complete{}); err != nil {
		t.Errorf("complete: %v", err)
	}

	err := Bindable(bare{})
	if err == nil || !strings.Contains(err.Error(), "Configure ImportState IdentitySchema") {
		t.Errorf("bare: %v", err)
	}

	if err := Bindable(moving{}); err == nil || !strings.Contains(err.Error(), "MoveState") {
		t.Errorf("moving: %v", err)
	}

	defer func() {
		if recover() == nil {
			t.Error("BindToNAS wrapped a resource it cannot bind")
		}
	}()

	BindToNAS(func() resource.Resource { return bare{} })()
}
