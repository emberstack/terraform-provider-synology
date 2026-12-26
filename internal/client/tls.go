package client

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
)

func buildTLSConfig(cfg Config) (*tls.Config, error) {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}

	if cfg.InsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true // The consumer opts in with insecure_skip_verify.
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
			tlsConfig.InsecureSkipVerify = true // The pin check in VerifyConnection replaces chain verification.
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
