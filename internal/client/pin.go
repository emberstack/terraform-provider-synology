package client

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"strings"
)

// SPKIPin returns the pin of cert's public key as tls_spki_sha256 takes it:
// the SHA-256 hash of its DER SubjectPublicKeyInfo, in standard base64.
func SPKIPin(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)

	return base64.StdEncoding.EncodeToString(sum[:])
}

// CheckSPKIPin returns why pin is not a pin the client accepts: the standard
// base64 encoding of a 32-byte SHA-256 hash.
func CheckSPKIPin(pin string) error {
	_, err := decodePin(pin)

	return err
}

func decodePin(pin string) ([sha256.Size]byte, error) {
	var sum [sha256.Size]byte

	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pin))
	if err != nil || len(raw) != sha256.Size {
		return sum, &ConfigError{What: fmt.Sprintf("tls_spki_sha256 entry %q is not a base64 SHA-256 hash of a public key (44 characters ending in =)", pin)}
	}

	copy(sum[:], raw)

	return sum, nil
}

// pinMismatchError is the handshake failure for a certificate whose public
// key matches no pin. classifyTransport gives it its own cause, tls-pin.
type pinMismatchError struct{}

func (pinMismatchError) Error() string {
	return "DSM's certificate public key matches no tls_spki_sha256 pin"
}

// pinVerifier returns a VerifyConnection callback that accepts a connection
// only when the leaf certificate's public key matches one of pins. It runs
// after Go's own verification, on every handshake, resumed ones included.
func pinVerifier(pins []string) (func(tls.ConnectionState) error, error) {
	want := make(map[[sha256.Size]byte]bool, len(pins))

	for _, pin := range pins {
		sum, err := decodePin(pin)
		if err != nil {
			return nil, err
		}

		want[sum] = true
	}

	return func(cs tls.ConnectionState) error {
		if len(cs.PeerCertificates) == 0 {
			return pinMismatchError{}
		}

		if !want[sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)] {
			return pinMismatchError{}
		}

		return nil
	}, nil
}
