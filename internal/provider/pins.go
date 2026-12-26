package provider

import (
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// validatePins checks tls_spki_sha256 in the provider block alone: each known
// pin's shape, and the conflict with insecure_skip_verify.
func validatePins(config synologyProviderModel, diags *diag.Diagnostics) {
	if !kit.Known(config.TLSSPKISHA256) {
		return
	}

	if isTrue(config.InsecureSkipVerify) && len(config.TLSSPKISHA256.Elements()) > 0 {
		diags.AddAttributeError(path.Root("tls_spki_sha256"), "Conflicting TLS settings",
			"tls_spki_sha256 and insecure_skip_verify are mutually exclusive: tls_spki_sha256 verifies DSM's public key, insecure_skip_verify skips verification.")
	}

	for _, v := range config.TLSSPKISHA256.Elements() {
		pin, ok := v.(types.String)
		if !ok || !kit.Known(pin) {
			continue
		}

		if err := client.CheckSPKIPin(pin.ValueString()); err != nil {
			diags.AddAttributeError(path.Root("tls_spki_sha256"), "Invalid certificate pin", err.Error())
		}
	}
}

// pinsOrEnv returns the configured pins, or those in EnvTLSSPKISHA256 when
// the attribute is null: an empty set in the provider block pins nothing. Blank
// entries of the variable are ignored, so an empty variable pins nothing.
func pinsOrEnv(v types.Set, env Env) []string {
	var pins []string

	if !v.IsNull() {
		for _, e := range v.Elements() {
			if s, ok := e.(types.String); ok && kit.Known(s) {
				pins = append(pins, s.ValueString())
			}
		}

		return pins
	}

	for _, p := range strings.Split(env.get(EnvTLSSPKISHA256), ",") {
		if p = strings.TrimSpace(p); p != "" {
			pins = append(pins, p)
		}
	}

	return pins
}
