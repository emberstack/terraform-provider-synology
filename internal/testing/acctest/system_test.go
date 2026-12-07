package acctest

import (
	"testing"
)

// fatalRecorder records a Fatalf instead of stopping the test.
type fatalRecorder struct {
	testing.TB
	failed bool
}

func (r *fatalRecorder) Helper() {}

func (r *fatalRecorder) Fatalf(string, ...any) { r.failed = true }

func TestCheckWebhookURL(t *testing.T) {
	t.Parallel()

	for raw, ok := range map[string]bool{
		"https://tfacc-x.example.invalid/hook?token=abc": true,
		"http://hooks.EXAMPLE.INVALID/":                  true,
		"https://192.0.2.25/hook":                        true,
		"https://[2001:db8::1]/hook":                     true,
		"https://hooks.example.com/hook":                 false,
		"https://10.0.0.1/hook":                          false,
		"https://example.invalid.attacker.test/":         false,
		"ftp://x.example.invalid/":                       false,
		"not a url":                                      false,
	} {
		r := &fatalRecorder{TB: t}
		CheckWebhookURL(r, raw)

		if r.failed == ok {
			t.Errorf("CheckWebhookURL(%q) refused = %t, want %t", raw, r.failed, !ok)
		}
	}
}
