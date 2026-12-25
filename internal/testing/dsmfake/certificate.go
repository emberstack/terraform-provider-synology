package dsmfake

import (
	"cmp"
	"crypto"
	"crypto/x509"
	"encoding/asn1"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// Certificates (SYNO.Core.Certificate, .CRT, .Service), answered as DSM
// 7.4.1 does. DSM starts with one default certificate, which serves KMIP,
// FTPS and DSM's own web service (system/default). Every reverse proxy rule
// is a service too (subscriber ReverseProxy, service its UUID, shown as its
// source host), on the default certificate until bound elsewhere. Imports
// need the session in the id cookie, check that the key matches the
// certificate, and allow descriptions another certificate has; deleting a
// certificate moves its services back to the default one.

// Codes DSM answers a certificate import with.
const (
	codeCertNotCertificate    = 5510
	codeCertNotKey            = 5511
	codeCertBadIntermediate   = 5512
	codeCertKeyMismatch       = 5514
	codeCertChainUnverifiable = 5517
)

// defaultCertID is the id of DSM's default certificate in the fake.
const defaultCertID = "DefCrt"

type fakeCert struct {
	id, desc  string
	isDefault bool
	cert      *x509.Certificate
}

type certState struct {
	certs map[string]*fakeCert
	// bound maps "<subscriber>/<service>" to a certificate id; a service
	// missing here is on the default certificate.
	bound map[string]string
	next  int
	// restartNext makes the next import, delete or Service.set answer
	// restart_httpd: true; every certificate request then fails until
	// downUntil, as while DSM's web server restarts. The outage starts with
	// the reply, not with the next request: a client that reads at once
	// meets it.
	restartNext bool
	downUntil   time.Time
	// after holds functions to run once after the next request to a key.
	after map[string]func()
	// namesDNSFirst lists DNS names before IP addresses (see
	// ListNamesDNSFirst).
	namesDNSFirst bool
	// asDefault records, per API method, whether the last import or CRT.set
	// sent as_default true (see LastAsDefault).
	asDefault map[string]bool
}

// restartOutage is how long the fake's web server restart lasts. A client
// that waits the provider's test read-back budget (one second) before it
// reads meets the end of the outage, and must try again.
const restartOutage = 1250 * time.Millisecond

// restart returns the restart_httpd a write answers, and starts the outage
// it announces. Callers hold f.mu.
func (s *certState) restart() bool {
	if !s.restartNext {
		return false
	}

	s.restartNext, s.downUntil = false, time.Now().Add(restartOutage)

	return true
}

// builtinServices are the services DSM lists on a fresh test DSM.
var builtinServices = []map[string]any{
	{"display_name": "KMIP", "display_name_i18n": "remote_key:kmip_tab_title", "isPkg": false, "owner": "root", "service": "kmip", "subscriber": "kmip"},
	{"display_name": "FTPS", "isPkg": false, "owner": "root", "service": "ftpd", "subscriber": "smbftpd"},
	{"display_name": "DSM Desktop Service", "display_name_i18n": "common:web_desktop", "isPkg": false, "multiple_cert": true, "owner": "root",
		"service": "default", "subscriber": "system", "user_setable": true},
}

func init() {
	apis := map[string]API{
		"SYNO.Core.Certificate":         {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Certificate.CRT":     {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		"SYNO.Core.Certificate.Service": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}

	registerUpload(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if api != "SYNO.Core.Certificate.CRT" && api != "SYNO.Core.Certificate.Service" && api != "SYNO.Core.Certificate" {
			return false
		}

		f.mu.Lock()

		s := f.certificates()
		after := s.after[key]
		delete(s.after, key)

		// Runs once the reply is written and the lock is free.
		defer func() {
			if after != nil {
				after()
			}
		}()

		defer f.mu.Unlock()

		if time.Now().Before(s.downUntil) {
			replyFail(w, 109)
			return true
		}

		switch key {
		case "SYNO.Core.Certificate.CRT.list":
			f.listCertificates(w, s)
		case "SYNO.Core.Certificate.CRT.set":
			id, _ := jsonValue[string](form, "id")
			desc, ok := jsonValue[string](form, "desc")
			asDefault, _ := jsonValue[bool](form, "as_default")
			s.recordAsDefault(key, asDefault)

			if c := s.certs[id]; c == nil || !ok {
				replyFail(w, 101)
			} else {
				c.desc = desc
				replyOK(w, nil)
			}
		case "SYNO.Core.Certificate.CRT.delete":
			ids, ok := jsonValue[[]string](form, "ids")
			if !ok {
				replyFail(w, 101)
				return true
			}

			for _, id := range ids {
				if c := s.certs[id]; c != nil && !c.isDefault {
					delete(s.certs, id)

					for svc, bound := range s.bound {
						if bound == id {
							delete(s.bound, svc)
						}
					}
				}
			}

			replyOK(w, map[string]any{"restart_httpd": s.restart()})
		case "SYNO.Core.Certificate.Service.set":
			f.setCertificateServices(w, s, form)
		default:
			replyFail(w, 103)
		}

		return true
	}, func(f *Fake, w http.ResponseWriter, key string, up *Upload) bool {
		if key != "SYNO.Core.Certificate.import" {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		// Uploads apply the queued failures here: the common path does not.
		code := f.popFailure(key)
		after := f.failAfter[key]
		delete(f.failAfter, key)
		ignore := f.ignore[key]
		delete(f.ignore, key)

		switch {
		case code != 0:
			replyFail(w, code)
		case ignore:
			replyOK(w, nil)
		case after != 0:
			f.importCertificate(httptest.NewRecorder(), f.certificates(), up)
			replyFail(w, after)
		default:
			f.importCertificate(w, f.certificates(), up)
		}

		return true
	})
}

// certificates returns the certificate state. Callers hold f.mu.
func (f *Fake) certificates() *certState {
	return familyState(f, "certificate", func() *certState {
		return &certState{certs: map[string]*fakeCert{defaultCertID: {id: defaultCertID, isDefault: true}}, bound: map[string]string{}}
	})
}

// services lists every service with the certificate it is on. Callers hold
// f.mu.
func (f *Fake) certServices(s *certState) []map[string]any {
	services := make([]map[string]any, 0, len(builtinServices))
	for _, svc := range builtinServices {
		services = append(services, maps.Clone(svc))
	}

	rules := f.appPortal().rules
	for _, id := range sortedKeys(rules) {
		frontend, _ := rules[id]["frontend"].(map[string]any)
		host, _ := frontend["fqdn"].(string)
		services = append(services, map[string]any{
			"display_name": host, "isPkg": false, "multiple_cert": true, "owner": "root", "service": id, "subscriber": "ReverseProxy", "user_setable": true,
		})
	}

	return services
}

func serviceKey(svc map[string]any) string {
	return fmt.Sprint(svc["subscriber"]) + "/" + fmt.Sprint(svc["service"])
}

func certTime(t interface{ Format(string) string }) string {
	return t.Format("Jan _2 15:04:05 2006 GMT")
}

func (f *Fake) listCertificates(w http.ResponseWriter, s *certState) {
	byCert := map[string][]map[string]any{}

	for _, svc := range f.certServices(s) {
		id := s.bound[serviceKey(svc)]
		if s.certs[id] == nil {
			id = defaultCertID
		}

		byCert[id] = append(byCert[id], svc)
	}

	ids := sortedKeys(s.certs)
	items := make([]map[string]any, 0, len(ids))

	for _, id := range ids {
		c := s.certs[id]
		item := map[string]any{
			"id": c.id, "desc": c.desc, "is_default": c.isDefault, "is_broken": false, "renewable": false, "user_deletable": true,
			"key_types": "", "signature_algorithm": "sha256WithRSAEncryption", "services": orEmpty(byCert[id]),
		}

		if c.cert == nil {
			item["subject"] = map[string]any{"common_name": "synology", "city": "Taipei", "country": "TW", "organization": "Synology Inc.", "sub_alt_name": []string{"synology"}}
			item["issuer"] = map[string]any{"common_name": "Synology Inc. CA", "city": "Taipei", "country": "TW", "organization": "Synology Inc."}
			item["valid_from"], item["valid_till"] = "Dec  5 15:18:48 2026 GMT", "Dec  6 15:18:48 2027 GMT"
		} else {
			item["subject"] = map[string]any{"common_name": c.cert.Subject.CommonName, "sub_alt_name": listedNames(c.cert, s.namesDNSFirst)}
			item["issuer"] = map[string]any{"common_name": c.cert.Issuer.CommonName}
			item["valid_from"], item["valid_till"] = certTime(c.cert.NotBefore.UTC()), certTime(c.cert.NotAfter.UTC())
		}

		items = append(items, item)
	}

	replyOK(w, map[string]any{"certificates": items})
}

func (f *Fake) importCertificate(w http.ResponseWriter, s *certState, up *Upload) {
	// DSM's certificate handler reads the session from the id cookie.
	if !up.CookieSession {
		replyFail(w, 119)
		return
	}

	files := map[string][]byte{}
	for _, file := range up.Files {
		files[file.Field] = file.Content
	}

	certBlock, _ := pem.Decode(files["cert"])
	if certBlock == nil {
		replyFail(w, codeCertNotCertificate)
		return
	}

	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		replyFail(w, codeCertNotCertificate)
		return
	}

	keyBlock, _ := pem.Decode(files["key"])
	if keyBlock == nil {
		replyFail(w, codeCertNotKey)
		return
	}

	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		replyFail(w, codeCertNotKey)
		return
	}

	if raw := files["inter_cert"]; len(raw) > 0 {
		block, _ := pem.Decode(raw)
		if block == nil {
			replyFail(w, codeCertBadIntermediate)
			return
		}

		inter, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			replyFail(w, codeCertBadIntermediate)
			return
		}

		if cert.CheckSignatureFrom(inter) != nil {
			replyFail(w, codeCertChainUnverifiable)
			return
		}
	}

	signer, ok := key.(crypto.Signer)
	if !ok || !reflect.DeepEqual(signer.Public(), cert.PublicKey) {
		replyFail(w, codeCertKeyMismatch)
		return
	}

	id, desc := up.Fields.Get("id"), up.Fields.Get("desc")
	s.recordAsDefault("SYNO.Core.Certificate.import", up.Fields.Get("as_default") == "true")

	if id != "" {
		c := s.certs[id]
		if c == nil {
			replyFail(w, 101)
			return
		}

		c.cert, c.desc = cert, desc
		replyOK(w, map[string]any{"id": id, "restart_httpd": s.restart()})

		return
	}

	s.next++
	id = fmt.Sprintf("Crt%03d", s.next)
	s.certs[id] = &fakeCert{id: id, desc: desc, cert: cert}

	replyOK(w, map[string]any{"id": id})
}

func (f *Fake) setCertificateServices(w http.ResponseWriter, s *certState, form url.Values) {
	var rows []struct {
		Service map[string]any `json:"service"`
		OldID   string         `json:"old_id"`
		ID      string         `json:"id"`
	}

	if err := json.Unmarshal([]byte(form.Get("settings")), &rows); err != nil || len(rows) == 0 {
		replyFail(w, 101)
		return
	}

	known := map[string]bool{}
	for _, svc := range f.certServices(s) {
		known[serviceKey(svc)] = true
	}

	for _, row := range rows {
		if !known[serviceKey(row.Service)] || s.certs[row.ID] == nil {
			replyFail(w, 101)
			return
		}
	}

	for _, row := range rows {
		s.bound[serviceKey(row.Service)] = row.ID
	}

	replyOK(w, map[string]any{"restart_httpd": s.restart()})
}

func (s *certState) recordAsDefault(apiMethod string, sent bool) {
	if s.asDefault == nil {
		s.asDefault = map[string]bool{}
	}

	s.asDefault[apiMethod] = sent
}

// LastAsDefault reports whether the last request to apiMethod
// (SYNO.Core.Certificate.import or SYNO.Core.Certificate.CRT.set) sent
// as_default true, as DSM's editor does for the default certificate.
func (f *Fake) LastAsDefault(apiMethod string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.certificates().asDefault[apiMethod]
}

// CertificateIDs returns the ids of every certificate, sorted, the default
// one included.
func (f *Fake) CertificateIDs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	ids := sortedKeys(f.certificates().certs)
	sort.Strings(ids)

	return ids
}

// CertificateDescription returns certificate id's description, and whether
// it exists.
func (f *Fake) CertificateDescription(id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	c := f.certificates().certs[id]
	if c == nil {
		return "", false
	}

	return c.desc, true
}

// CertificateCommonName returns certificate id's subject common name.
func (f *Fake) CertificateCommonName(id string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	c := f.certificates().certs[id]
	if c == nil || c.cert == nil {
		return ""
	}

	return c.cert.Subject.CommonName
}

// RemoveCertificate deletes certificate id, as in DSM; its services go back
// to the default certificate.
func (f *Fake) RemoveCertificate(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.certificates()
	delete(s.certs, id)

	for svc, bound := range s.bound {
		if bound == id {
			delete(s.bound, svc)
		}
	}
}

// CertificateOf returns the id of the certificate the service
// subscriber/service is on.
func (f *Fake) CertificateOf(subscriber, service string) string {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.certificates()
	if id := s.bound[subscriber+"/"+service]; s.certs[id] != nil {
		return id
	}

	return defaultCertID
}

// BindCertificate moves the service subscriber/service to certificate id,
// as a change made in DSM.
func (f *Fake) BindCertificate(subscriber, service, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.certificates().bound[subscriber+"/"+service] = id
}

// MakeDefaultCertificate makes certificate id the default, as in DSM.
func (f *Fake) MakeDefaultCertificate(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, c := range f.certificates().certs {
		c.isDefault = c.id == id
	}
}

// RestartWebServerOnce makes the next certificate import of an existing id,
// delete or Service.set answer restart_httpd: true, and every certificate
// request fail with 109 for restartOutage from that reply on, as while DSM's
// web server restarts.
func (f *Fake) RestartWebServerOnce() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.certificates().restartNext = true
}

// DefaultCertificateID is the id of the fake's default certificate.
const DefaultCertificateID = defaultCertID

// ListNamesDNSFirst makes the fake list a certificate's DNS names before its
// IP addresses, unlike DSM 7.4.1, as another DSM version might: a list the
// provider must take as the same names.
func (f *Fake) ListNamesDNSFirst() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.certificates().namesDNSFirst = true
}

// listedNames are the subject alternative names DSM 7.4.1 lists for cert:
// its DNS names and IP addresses (in canonical text), in the certificate's
// own order, without e-mail addresses (seen with a certificate that lists an
// IP address first, and e-mail addresses among the others). With dnsFirst,
// the DNS names come first.
func listedNames(cert *x509.Certificate, dnsFirst bool) []string {
	names := listedInOrder(cert)
	if dnsFirst {
		slices.SortStableFunc(names, func(a, b string) int {
			return cmp.Compare(boolInt(net.ParseIP(a) != nil), boolInt(net.ParseIP(b) != nil))
		})
	}

	return names
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}

func listedInOrder(cert *x509.Certificate) []string {
	names := []string{}

	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(asn1.ObjectIdentifier{2, 5, 29, 17}) {
			continue
		}

		var seq asn1.RawValue
		if _, err := asn1.Unmarshal(ext.Value, &seq); err != nil {
			return names
		}

		for rest := seq.Bytes; len(rest) > 0; {
			var v asn1.RawValue

			var err error
			if rest, err = asn1.Unmarshal(rest, &v); err != nil {
				return names
			}

			switch {
			case v.Class != asn1.ClassContextSpecific:
			case v.Tag == 2:
				names = append(names, string(v.Bytes))
			case v.Tag == 7:
				names = append(names, net.IP(v.Bytes).String())
			}
		}
	}

	return names
}

// AfterCertificateOnce runs fn once, right after the fake answers the next
// request to apiMethod (a SYNO.Core.Certificate.CRT or .Service method), as
// work another client does between two of the provider's calls.
func (f *Fake) AfterCertificateOnce(apiMethod string, fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.certificates()
	if s.after == nil {
		s.after = map[string]func(){}
	}

	s.after[apiMethod] = fn
}
