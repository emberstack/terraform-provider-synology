package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestEncodeJSONValues(t *testing.T) {
	cases := []struct {
		value any
		want  string
	}{
		{"all", `"all"`},
		{"123", `"123"`},
		{"true", `"true"`},
		{`a"b\c`, `"a\"b\\c"`},
		{"<&>", `"<&>"`},
		{"", `""`},
		{0, `0`},
		{-1, `-1`},
		{true, `true`},
		{[]string{"hidden", "recyclebin"}, `["hidden","recyclebin"]`},
		{NewSecret("p@ss"), `"p@ss"`},
		{json.RawMessage(`{"a":1}`), `{"a":1}`},
	}

	for _, tc := range cases {
		got, err := encodeValue(FormatJSON, tc.value)
		if err != nil {
			t.Fatalf("encodeValue(%#v): %v", tc.value, err)
		}

		if got != tc.want {
			t.Errorf("encodeValue(%#v) = %s, want %s", tc.value, got, tc.want)
		}

		if !json.Valid([]byte(got)) {
			t.Errorf("encodeValue(%#v) = %s is not valid JSON", tc.value, got)
		}
	}

	if _, err := encodeValue(FormatJSON, json.RawMessage(`{bad`)); err == nil {
		t.Error("invalid json.RawMessage accepted")
	}
}

// Strings that trip naive encoders must survive a JSON round trip unchanged.
func TestEncodeJSONRoundTrip(t *testing.T) {
	for _, s := range []string{"line\nbreak", "\u2028\u2029", "nul\x00byte", "quote\"back\\slash", "emoji \U0001F642", "{}", "[1]", "null", "123"} {
		got, err := encodeValue(FormatJSON, s)
		if err != nil {
			t.Fatalf("encodeValue(%q): %v", s, err)
		}

		var back string
		if err := json.Unmarshal([]byte(got), &back); err != nil || back != s {
			t.Errorf("round trip of %q gave %q (%v)", s, back, err)
		}
	}
}

func TestEncodeRawValues(t *testing.T) {
	for value, want := range map[any]string{"verbatim \"text\"": "verbatim \"text\"", 7: "7", int64(9): "9"} {
		got, err := encodeValue(FormatRaw, value)
		if err != nil || got != want {
			t.Errorf("encodeValue(raw, %#v) = %q, %v", value, got, err)
		}
	}

	if got, _ := encodeValue(FormatRaw, NewSecret("p@ss")); got != "p@ss" {
		t.Errorf("raw secret = %q", got)
	}

	for _, value := range []any{true, []string{"a"}, map[string]int{"a": 1}} {
		if _, err := encodeValue(FormatRaw, value); err == nil {
			t.Errorf("encodeValue(raw, %#v) accepted a composite", value)
		}
	}
}

func TestReservedParamsRejected(t *testing.T) {
	for _, key := range []string{"api", "version", "method", "_sid", "SynoToken"} {
		if err := encodeParams(FormatJSON, Params{key: "x"}, url.Values{}); err == nil {
			t.Errorf("parameter %q accepted", key)
		}
	}
}

func TestResolveFailsClosed(t *testing.T) {
	f := dsmfake.New(t)
	f.APIs["SYNO.Test.Traversal"] = dsmfake.API{Path: "../escape.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}
	f.APIs["SYNO.Test.Old"] = dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"}
	f.APIs["SYNO.Test.Raw"] = dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1}

	c, err := New(Config{Endpoint: f.URL(), InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()

	_, _, err = c.resolve(ctx, Method{API: "SYNO.Test.Missing", Name: "get", Versions: []int{1}})
	var unsupported *UnsupportedAPIError
	if !errors.As(err, &unsupported) || unsupported.Present {
		t.Errorf("missing API: %v", err)
	}

	_, _, err = c.resolve(ctx, Method{API: "SYNO.Test.Old", Name: "get", Versions: []int{4, 3}})
	if !errors.As(err, &unsupported) || !unsupported.Present {
		t.Errorf("version out of range: %v", err)
	}

	_, version, err := c.resolve(ctx, Method{API: "SYNO.Test.Old", Name: "get", Versions: []int{3, 2, 1}})
	if err != nil || version != 2 {
		t.Errorf("preferred version: %d, %v", version, err)
	}

	_, _, err = c.resolve(ctx, Method{API: "SYNO.Test.Traversal", Name: "get", Versions: []int{1}})
	var unexpected *UnexpectedReplyError
	if !errors.As(err, &unexpected) {
		t.Errorf("path traversal: %v", err)
	}

	_, _, err = c.resolve(ctx, Method{API: "SYNO.Test.Raw", Name: "get", Versions: []int{1}, Format: FormatJSON})
	var mismatch *FormatMismatchError
	if !errors.As(err, &mismatch) {
		t.Errorf("format mismatch: %v", err)
	}
}

func TestShapeOf(t *testing.T) {
	var in any
	if err := json.Unmarshal([]byte(`{"a":"x","b":1,"c":true,"d":null,"e":[{"f":"y"},{"f":"z"}],"g":[]}`), &in); err != nil {
		t.Fatal(err)
	}

	got, _ := json.Marshal(shapeOf(in))
	want := `{"a":"string","b":"number","c":"bool","d":"null","e":[{"f":"string"}],"g":[]}`

	if string(got) != want {
		t.Fatalf("shapeOf = %s, want %s", got, want)
	}
}

// Keys missing from the first element must still show, and differing types
// must be reported, not hidden.
func TestShapeOfMergesArrayElements(t *testing.T) {
	var in any
	if err := json.Unmarshal([]byte(`[{"name":"a","uid":1},{"name":"b","uid":"2","email":"x"},{"name":"c","extra":{"k":true}}]`), &in); err != nil {
		t.Fatal(err)
	}

	got, _ := json.Marshal(shapeOf(in))
	want := `[{"email":"string","extra":{"k":"bool"},"name":"string","uid":"number|string"}]`

	if string(got) != want {
		t.Fatalf("shapeOf = %s, want %s", got, want)
	}
}

// Objects keyed by ids record as one "*" key holding the merge of their
// values, also below arrays; other paths and empty objects stay as they are.
func TestCollapseKeys(t *testing.T) {
	var in any
	if err := json.Unmarshal([]byte(`{"p-1":{"name":"a","c":[{"n":{"net-1":{"ip":"x"}}}]},"p-2":{"name":"b","extra":1},"q":{}}`), &in); err != nil {
		t.Fatal(err)
	}

	shape := shapeOf(in)
	shape = collapseKeys(shape, "q")
	shape = collapseKeys(shape, "")
	shape = collapseKeys(shape, "*.c.n")
	shape = collapseKeys(shape, "missing.path")

	got, _ := json.Marshal(shape)
	want := `{"*":{"c":[{"n":{"*":{"ip":"string"}}}],"extra":"number","name":"string"}}`

	if string(got) != want {
		t.Fatalf("collapseKeys = %s, want %s", got, want)
	}
}

func TestOutcomeUnknown(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"sent transport failure", &TransportError{Cause: "reset", Sent: true}, true},
		{"unsent transport failure", &TransportError{Cause: "connect"}, false},
		{"crash page", &CrashError{StatusCode: 500}, true},
		{"unexpected reply", &UnexpectedReplyError{What: "x"}, true},
		{"server error", &HTTPError{StatusCode: 502}, true},
		{"client error", &HTTPError{StatusCode: 404}, false},
		{"redirect", &HTTPError{StatusCode: 307, Redirect: true}, false},
		{"busy", &APIError{Code: 117}, true},
		{"session lost", &APIError{Code: 119}, true},
		{"permission denied", &APIError{Code: 105}, false},
		{"family code", &APIError{Code: 3206}, false},
		{"write guard", &RequestError{What: "write guard"}, false},
		{"sign-in", &AuthError{Code: 400}, false},
		{"sign-in before a write", &NotSentError{Err: &TransportError{Cause: "reset", Sent: true}}, false},
		{"nil", nil, false},
	}

	for _, tc := range cases {
		if got := OutcomeUnknown(tc.err); got != tc.want {
			t.Errorf("%s: OutcomeUnknown = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A Secret inside a list or an object would be sent as "[redacted]"; it fails
// to encode instead.
func TestNestedSecretIsRefused(t *testing.T) {
	for _, value := range []any{
		map[string]any{"password": NewSecret("real")},
		[]any{NewSecret("real")},
		struct{ P Secret }{NewSecret("real")},
	} {
		if encoded, err := encodeValue(FormatJSON, value); err == nil {
			t.Errorf("%T encoded as %s, want an error", value, encoded)
		}
	}

	if got, err := encodeValue(FormatJSON, NewSecret("real")); err != nil || got != `"real"` {
		t.Errorf("a top-level Secret encoded as %s, %v", got, err)
	}
}
