package certificate

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// DSM's own web service: the one that serves DSM's interface and Web API on
// its HTTPS port. The family never moves it.
const (
	DSMWebSubscriber = "system"
	DSMWebService    = "default"
)

// ReverseProxySubscriber is the subscriber of reverse proxy rules' services;
// the service is the rule's UUID.
const ReverseProxySubscriber = "ReverseProxy"

// Name is a certificate's subject or issuer.
type Name struct {
	CommonName   string
	Organization string
	Country      string
	City         string
}

// Service is one service a certificate serves.
type Service struct {
	Subscriber  string
	Service     string
	DisplayName string
	IsPackage   bool
	// UserSettable is DSM's user_setable flag; nil when DSM leaves it out.
	UserSettable *bool

	// raw is the service object as DSM listed it, which Service.set wants
	// back unchanged.
	raw map[string]any
}

// Key is the service's binding identity, "<subscriber>/<service>".
func (s Service) Key() string {
	return s.Subscriber + "/" + s.Service
}

// IsDSMWeb reports DSM's own web service.
func (s Service) IsDSMWeb() bool {
	return s.Subscriber == DSMWebSubscriber && s.Service == DSMWebService
}

// Certificate is one certificate DSM holds. DSM gives no fingerprint, serial
// or PEM: a certificate is compared by its subject, issuer and validity.
type Certificate struct {
	ID          string
	Description string
	IsDefault   bool
	IsBroken    bool
	Renewable   bool
	// UserDeletable is false for certificates DSM keeps itself.
	UserDeletable      bool
	KeyTypes           string
	SignatureAlgorithm string
	Subject            Name
	// SubjectAltNames are the subject alternative names, as DSM lists them.
	SubjectAltNames []string
	Issuer          Name
	// NotBefore and NotAfter are zero when DSM's text does not parse.
	NotBefore time.Time
	NotAfter  time.Time
	Services  []Service
}

// ServesDSMWeb reports whether the certificate serves DSM's own web service.
func (c Certificate) ServesDSMWeb() bool {
	return slices.ContainsFunc(c.Services, Service.IsDSMWeb)
}

// validityLayout is OpenSSL's text form, "Dec  5 15:18:48 2026 GMT".
const validityLayout = "Jan _2 15:04:05 2006 MST"

// ParseValidity reads DSM's validity text; the zero time when it does not
// parse.
func ParseValidity(s string) time.Time {
	t, err := time.Parse(validityLayout, strings.Join(strings.Fields(s), " "))
	if err != nil {
		if t, err = time.Parse("Jan 2 15:04:05 2006 MST", strings.Join(strings.Fields(s), " ")); err != nil {
			return time.Time{}
		}
	}

	return t.UTC()
}

type wireName struct {
	CommonName   string   `json:"common_name"`
	Organization string   `json:"organization"`
	Country      string   `json:"country"`
	City         string   `json:"city"`
	SubAltName   []string `json:"sub_alt_name"`
}

func (n wireName) name() Name {
	return Name{CommonName: n.CommonName, Organization: n.Organization, Country: n.Country, City: n.City}
}

type wireCertificate struct {
	ID                 *string           `json:"id"`
	Desc               *string           `json:"desc"`
	IsDefault          bool              `json:"is_default"`
	IsBroken           bool              `json:"is_broken"`
	Renewable          bool              `json:"renewable"`
	UserDeletable      bool              `json:"user_deletable"`
	KeyTypes           string            `json:"key_types"`
	SignatureAlgorithm string            `json:"signature_algorithm"`
	ValidFrom          string            `json:"valid_from"`
	ValidTill          string            `json:"valid_till"`
	Subject            wireName          `json:"subject"`
	Issuer             wireName          `json:"issuer"`
	Services           []json.RawMessage `json:"services"`
}

func decodeService(raw json.RawMessage) (Service, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var o map[string]any
	if err := dec.Decode(&o); err != nil || o == nil {
		return Service{}, false
	}

	subscriber, ok1 := o["subscriber"].(string)
	service, ok2 := o["service"].(string)
	name, _ := o["display_name"].(string)
	pkg, _ := o["isPkg"].(bool)

	s := Service{Subscriber: subscriber, Service: service, DisplayName: name, IsPackage: pkg, raw: o}
	if v, ok := o["user_setable"].(bool); ok {
		s.UserSettable = &v
	}

	return s, ok1 && ok2 && subscriber != "" && service != ""
}

// List returns every certificate, sorted by description, then id. Every
// certificate read registers its id with the write guard under its
// description, and every service under its display name.
func List(ctx context.Context, c *client.Client) ([]Certificate, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: what}
	}

	var data struct {
		Certificates []wireCertificate `json:"certificates"`
	}

	if err := c.Call(ctx, MethodList, client.Params{}, &data); err != nil {
		return nil, err
	}

	if data.Certificates == nil {
		return nil, unexpected("the reply has no certificates array")
	}

	out := make([]Certificate, 0, len(data.Certificates))

	for _, w := range data.Certificates {
		if w.ID == nil || *w.ID == "" || w.Desc == nil {
			return nil, unexpected("a certificate lacks its id or description")
		}

		cert := Certificate{
			ID:                 *w.ID,
			Description:        *w.Desc,
			IsDefault:          w.IsDefault,
			IsBroken:           w.IsBroken,
			Renewable:          w.Renewable,
			UserDeletable:      w.UserDeletable,
			KeyTypes:           w.KeyTypes,
			SignatureAlgorithm: w.SignatureAlgorithm,
			Subject:            w.Subject.name(),
			SubjectAltNames:    w.Subject.SubAltName,
			Issuer:             w.Issuer.name(),
			NotBefore:          ParseValidity(w.ValidFrom),
			NotAfter:           ParseValidity(w.ValidTill),
			Services:           []Service{},
		}

		if cert.SubjectAltNames == nil {
			cert.SubjectAltNames = []string{}
		}

		for _, raw := range w.Services {
			s, ok := decodeService(raw)
			if !ok {
				return nil, unexpected("a service lacks its subscriber or service")
			}

			c.SeeID(ServiceScope, s.Service, s.DisplayName)
			cert.Services = append(cert.Services, s)
		}

		c.SeeID(CertificateScope, cert.ID, cert.Description)
		out = append(out, cert)
	}

	slices.SortFunc(out, func(a, b Certificate) int {
		if d := strings.Compare(a.Description, b.Description); d != 0 {
			return d
		}

		return strings.Compare(a.ID, b.ID)
	})

	return out, nil
}

// Find returns the certificate id, or found=false.
func Find(ctx context.Context, c *client.Client, id string) (Certificate, bool, error) {
	certs, err := List(ctx, c)
	if err != nil {
		return Certificate{}, false, err
	}

	for _, cert := range certs {
		if cert.ID == id {
			return cert, true, nil
		}
	}

	return Certificate{}, false, nil
}

// FindService returns the service subscriber/service and the certificate it
// is listed under, or found=false. Every service is listed under exactly one
// certificate.
func FindService(certs []Certificate, subscriber, service string) (Service, Certificate, bool) {
	for _, cert := range certs {
		for _, s := range cert.Services {
			if s.Subscriber == subscriber && s.Service == service {
				return s, cert, true
			}
		}
	}

	return Service{}, Certificate{}, false
}

// Default returns the default certificate, or found=false.
func Default(certs []Certificate) (Certificate, bool) {
	for _, cert := range certs {
		if cert.IsDefault {
			return cert, true
		}
	}

	return Certificate{}, false
}
