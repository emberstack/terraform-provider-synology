package client

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net/url"
	"os"
	"strings"
)

// CheckEndpoint returns why raw is not an endpoint the client accepts: an
// HTTPS origin without credentials, path or query.
func CheckEndpoint(raw string) error {
	_, err := parseEndpoint(raw)

	return err
}

func parseEndpoint(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, &ConfigError{What: "endpoint is required"}
	}

	// Go's parse error quotes the input, which may carry userinfo, so the
	// message is fixed.
	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return nil, &ConfigError{What: "endpoint is not a valid URL"}
	}

	if u.User != nil {
		return nil, &ConfigError{What: "endpoint must not contain credentials"}
	}

	if u.Scheme != "https" {
		return nil, &ConfigError{What: fmt.Sprintf("endpoint must use https, got %q", u.Scheme)}
	}

	if u.Host == "" {
		return nil, &ConfigError{What: "endpoint has no host"}
	}

	if u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return nil, &ConfigError{What: "endpoint must be an origin only, such as https://nas.example.com:5001"}
	}

	return u, nil
}

func buildTLSConfig(cfg Config) (*tls.Config, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}

	if cfg.InsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true //nolint:gosec // Opt-in through insecure_skip_verify; the provider warns when it is set.
		return tlsConfig, nil
	}

	if len(cfg.TLSSPKISHA256) > 0 {
		verify, err := pinVerifier(cfg.TLSSPKISHA256)
		if err != nil {
			return nil, err
		}

		// VerifyConnection runs on every handshake, after Go's own checks.
		// Without ca_file the pin is the only check: the CA and hostname
		// are not verified, as tls_spki_sha256 documents.
		tlsConfig.VerifyConnection = verify
		if cfg.CAFile == "" {
			tlsConfig.InsecureSkipVerify = true //nolint:gosec // The pin check in VerifyConnection replaces chain verification.
		}
	}

	if cfg.CAFile == "" {
		return tlsConfig, nil
	}

	pem, err := os.ReadFile(cfg.CAFile)
	if err != nil {
		return nil, &ConfigError{What: fmt.Sprintf("ca_file %s cannot be read", cfg.CAFile)}
	}

	// ca_file replaces the system roots: a NAS behind a private CA gains
	// nothing from letting every public CA vouch for its name.
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, &ConfigError{What: fmt.Sprintf("ca_file %s contains no PEM certificates", cfg.CAFile)}
	}

	tlsConfig.RootCAs = pool

	return tlsConfig, nil
}
