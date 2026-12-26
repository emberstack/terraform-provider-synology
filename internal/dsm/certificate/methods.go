// Package certificate is Control Panel > Security > Certificate: the
// certificates DSM holds (SYNO.Core.Certificate.CRT), importing them
// (SYNO.Core.Certificate) and the services each one serves
// (SYNO.Core.Certificate.Service).
//
// MakeDefault alone makes another certificate the default; every other write
// sends as_default only to keep the default certificate the default. Rebinding
// DSM's own web service (system/default) or replacing the material of the
// certificate it uses changes the certificate DSM serves on its own HTTPS
// port, which the provider connects to: the caller's TLS settings must
// accept the new one.
package certificate

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	certAPI    = "SYNO.Core.Certificate"
	crtAPI     = "SYNO.Core.Certificate.CRT"
	serviceAPI = "SYNO.Core.Certificate.Service"
)

// Scopes the write guard registers ids in: certificates under their
// description, and services under their display name (a reverse proxy rule's
// service is its UUID, shown as its source host).
const (
	CertificateScope = crtAPI
	ServiceScope     = serviceAPI
)

// Codes DSM answers an import with.
const (
	CodeNotCertificate    = 5510
	CodeNotPrivateKey     = 5511
	CodeBadIntermediate   = 5512
	CodeUnknownCipher     = 5513
	CodeKeyMismatch       = 5514
	CodeUntrustedIssuer   = 5515
	CodeNotUTF8           = 5516
	CodeChainUnverifiable = 5517
	CodeDSAUnsupported    = 5518
	CodeInsecure          = 5534
)

var importCodes = map[int]string{
	CodeNotCertificate:    "the certificate is not a PEM certificate",
	CodeNotPrivateKey:     "the private key is not a PEM private key",
	CodeBadIntermediate:   "the intermediate certificate is not valid",
	CodeUnknownCipher:     "the key uses a cipher DSM does not know",
	CodeKeyMismatch:       "the private key does not match the certificate",
	CodeUntrustedIssuer:   "the certificate's issuer is not trusted",
	CodeNotUTF8:           "a file is not UTF-8",
	CodeChainUnverifiable: "the certificate does not verify against the intermediate certificates",
	CodeDSAUnsupported:    "DSA keys are not supported",
	CodeInsecure:          "the certificate is insecure, such as a key of 1024 bits or less",
}

// restartTimeout bounds a write whose reply waits for DSM's web server to
// restart.
const restartTimeout = 3 * time.Minute

// The methods. Every call is a POST. import is a multipart upload, which DSM
// answers with 119 unless the session also travels in the id cookie; it
// reads the text fields, sent before the files, verbatim: id ("" for a new
// certificate, an id to replace that certificate's material in place), desc,
// and the file parts key, cert and inter_cert. as_default: true on a set makes
// that certificate the default (MakeDefault), and on a set or an import keeps
// the default certificate the default, as DSM's editor does when it writes
// one. Writes may answer restart_httpd: true, when DSM restarts its web server
// to load a certificate it serves.
var (
	MethodList = client.Method{API: crtAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

	// MethodImport carries the description, named with the write prefix in
	// tests, and, for a replace, an id read on such a certificate.
	MethodImport = client.Method{
		API: certAPI, Name: "import", Versions: []int{1}, Format: client.FormatJSON, Codes: importCodes, Timeout: restartTimeout,
		SessionCookie: true,
		Checks: []client.Check{
			{Param: "desc", Is: client.IsName},
			{Param: "id", Is: client.IsSeenID, Scope: CertificateScope, Optional: true},
		},
	}
	MethodSet = client.Method{
		API: crtAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Timeout: restartTimeout,
		Checks: []client.Check{
			{Param: "id", Is: client.IsSeenID, Scope: CertificateScope},
			{Param: "desc", Is: client.IsName},
		},
	}
	MethodDelete = client.Method{
		API: crtAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Timeout: restartTimeout,
		Checks: []client.Check{{Param: "ids", At: "[]", Is: client.IsSeenID, Scope: CertificateScope}},
	}
	// MethodServiceSet moves services between certificates. In tests every
	// service it moves must be one read with a prefixed display name, such as
	// a tfacc- reverse proxy rule's.
	MethodServiceSet = client.Method{
		API: serviceAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Timeout: restartTimeout,
		Checks: []client.Check{{Param: "settings", At: "[].service.service", Is: client.IsSeenID, Scope: ServiceScope}},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodList, MethodImport, MethodSet, MethodDelete, MethodServiceSet}
