package provider_test

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func randomPin(t *testing.T) string {
	t.Helper()

	b := make([]byte, sha256.Size)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return base64.StdEncoding.EncodeToString(b)
}

// pinnedConfig points the provider at f with TLS verified by pins only:
// insecure_skip_verify is off, and pins, when not empty, is the
// tls_spki_sha256 list as HCL.
func pinnedConfig(f *dsmfake.Fake, pins, body string) string {
	block := "provider \"synology\" {\n  endpoint             = \"" + f.URL() + "\"\n  insecure_skip_verify = false\n"
	if pins != "" {
		block += "  tls_spki_sha256      = " + pins + "\n"
	}

	return block + "}\n" + body
}

// TestTLSPinning: a pin of the fake's public key, from the provider block or
// the environment, is all the provider needs to trust the fake's self-signed
// certificate; a pin that does not match stops the connection.
func TestTLSPinning(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	pin := client.SPKIPin(f.Server.Certificate())
	other := randomPin(t)

	const groups = `data "synology_groups" "all" {}`

	cases := map[string]struct {
		env    []string
		pins   string
		expect *regexp.Regexp
	}{
		"block":            {pins: `["` + other + `", "` + pin + `"]`},
		"environment":      {env: []string{provider.EnvTLSSPKISHA256, " " + other + " , " + pin + ","}},
		"block wins":       {env: []string{provider.EnvTLSSPKISHA256, other}, pins: `["` + pin + `"]`},
		"mismatch":         {pins: `["` + other + `"]`, expect: regexp.MustCompile(`cannot\s+reach\s+DSM\s+\(tls-pin\)`)},
		"mismatch via env": {env: []string{provider.EnvTLSSPKISHA256, other}, expect: regexp.MustCompile(`\(tls-pin\)`)},
		"no pin, no CA":    {expect: regexp.MustCompile(`x509-unknown-authority`)},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			step := resource.TestStep{Config: pinnedConfig(f, tc.pins, groups), ExpectError: tc.expect}
			if tc.expect == nil {
				step.Check = resource.TestCheckResourceAttr("data.synology_groups.all", "groups.#", "3")
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, tc.env...)),
				Steps:                    []resource.TestStep{step},
			})
		})
	}
}

func TestTLSPinValidation(t *testing.T) {
	t.Parallel()

	pin := randomPin(t)

	cases := map[string]struct {
		block string
		env   []string
		want  string
	}{
		"with insecure_skip_verify": {block: `insecure_skip_verify = true` + "\n  tls_spki_sha256 = [\"" + pin + "\"]", want: `tls_spki_sha256\s+and\s+insecure_skip_verify\s+are\s+mutually\s+exclusive`},
		"malformed pin":             {block: `tls_spki_sha256 = ["sha256/abc"]`, want: `not\s+a\s+base64\s+SHA-256\s+hash`},
		// The environment is merged in Configure, which enforces the same
		// conflict.
		"env with insecure_skip_verify": {block: `insecure_skip_verify = true`, env: []string{provider.EnvTLSSPKISHA256, pin}, want: `mutually\s+exclusive`},
		"malformed env pin":             {env: []string{provider.EnvTLSSPKISHA256, "abc"}, want: `not\s+a\s+base64\s+SHA-256\s+hash`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			env := map[string]string{}
			for i := 0; i+1 < len(tc.env); i += 2 {
				env[tc.env[i]] = tc.env[i+1]
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(env),
				Steps: []resource.TestStep{{
					Config:      "provider \"synology\" {\n  endpoint = \"https://nas.example.com:5001\"\n  " + tc.block + "\n}\n\ndata \"synology_api_info\" \"all\" {}\n",
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// TestNotAdministratorDiagnostic: DSM's 105 reaches the user as the
// administrator requirement.
func TestNotAdministratorDiagnostic(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.FailOnce("SYNO.Core.Group.list", client.CodeNoPermission) },
			Config:      acctest.FakeConfig(f, `data "synology_groups" "all" {}`),
			ExpectError: regexp.MustCompile(`DSM\s+error\s+105[\s\S]*must\s+be\s+a\s+member\s+of\s+the\s+administrators\s+group`),
		}},
	})
}
