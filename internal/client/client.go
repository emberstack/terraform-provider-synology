// Package client talks to the Synology DSM Web API: transport, TLS, sign-in
// and session, the API list, request encoding, the error model, the write
// guard and the reply-shape recorder. It knows no API family; the dsm packages
// describe each method it calls.
//
// Every request is a POST to /webapi/<cgi> with no query string, so nothing
// secret lands in a URL or a proxy's request log, and redirects are never
// followed. Over an http endpoint nothing encrypts a request: the password and
// the session travel in clear text, and a forward proxy the environment names
// (HTTP_PROXY) receives every request whole, body and headers.
package client

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"
)

// DefaultTimeout bounds a single request attempt.
const DefaultTimeout = 60 * time.Second

// maxResponseBytes caps how much of a response body is read.
const maxResponseBytes = 32 << 20

// Config holds everything needed to build a Client.
type Config struct {
	// Endpoint is the DSM origin, for example https://nas.example.com:5001.
	// The TLS settings below are not used for the connection to an http origin.
	Endpoint string

	Username string
	Password Secret

	// CAFile is a PEM bundle used as the only trust anchor for DSM's certificate.
	CAFile string

	// InsecureSkipVerify disables TLS certificate and hostname verification.
	InsecureSkipVerify bool

	// TLSSPKISHA256 pins DSM's certificate: base64 SHA-256 hashes of the
	// SubjectPublicKeyInfo DSM's leaf certificate may carry (SPKIPin). With
	// pins, a connection is accepted only when the leaf's public key matches
	// one; the CA and hostname are not checked unless CAFile is also set,
	// and then both checks apply. Conflicts with InsecureSkipVerify.
	TLSSPKISHA256 []string

	// Timeout bounds one request attempt. Defaults to DefaultTimeout. A method
	// with a longer timeout of its own (Method.Timeout) keeps that one.
	Timeout time.Duration

	UserAgent string

	// ShapeDir, when set, receives the key and type structure of every DSM
	// response, never its values. Used to record fixtures from a real DSM.
	ShapeDir string

	// WritePrefix, when set, refuses every write whose target object name does
	// not start with it. Acceptance tests set it so they can only ever touch
	// objects they created.
	WritePrefix string

	// WriteSettings, with WritePrefix, also admits writes to settings DSM
	// keeps once, such as a file service's configuration. They name no object
	// the prefix could check, so a test DSM has to allow them explicitly.
	WriteSettings bool

	// WriteAllow, with WritePrefix, lists by class the names of objects a
	// test may write although they cannot carry the prefix, such as
	// "image": {"busybox"} or "package": {"PDFViewer"}. A method's IsAllowed
	// checks admit only these. An entry also admits the name with a tag
	// (busybox admits busybox:1.36).
	WriteAllow map[string][]string

	// CredentialsHint tells the user where credentials come from; it ends the
	// error for a call that needs a session when none are set.
	CredentialsHint string

	// Log, when set, receives one debug line per request, and one when reply
	// shapes cannot be written to ShapeDir. The fields never carry a parameter,
	// header or reply body.
	Log func(ctx context.Context, msg string, fields map[string]any)
}

// Client is a DSM Web API client. It is safe for concurrent use. It logs in
// lazily, on the first call that needs a session.
type Client struct {
	base        *url.URL
	http        *http.Client
	userAgent   string
	timeout     time.Duration
	username    string
	shapeDir    string
	writePrefix string

	writeSettings bool
	writeAllow    map[string][]string

	// confirmMu guards confirmRefusal: the confirmation DSM refused for the
	// password numbered confirmRefusedGen, which every later confirmation of
	// that password returns without asking DSM again.
	confirmMu         sync.Mutex
	confirmRefusal    error
	confirmRefusedGen uint64

	// seenMu guards seen: ids of objects whose name the client has read and
	// found to start with writePrefix, by scope. The write guard admits
	// id-keyed writes only to them.
	seenMu sync.Mutex
	seen   map[string]map[string]string

	apis apiList

	// shapeFailure reports the first recording that could not be written.
	shapeFailure sync.Once

	sess session

	credentialsHint string

	log func(ctx context.Context, msg string, fields map[string]any)
}

// New validates cfg and returns a Client. It does not contact DSM.
func New(cfg Config) (*Client, error) {
	base, err := parseEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}

	if cfg.InsecureSkipVerify && cfg.CAFile != "" {
		return nil, &ConfigError{What: "ca_file and insecure_skip_verify are mutually exclusive"}
	}

	if cfg.InsecureSkipVerify && len(cfg.TLSSPKISHA256) > 0 {
		return nil, &ConfigError{What: "tls_spki_sha256 and insecure_skip_verify are mutually exclusive"}
	}

	tlsConfig, err := buildTLSConfig(cfg)
	if err != nil {
		return nil, err
	}

	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = tlsConfig
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.IdleConnTimeout = 30 * time.Second
	transport.MaxIdleConnsPerHost = 4

	// HTTP/1.1 only: DSM gains nothing from HTTP/2, and Go's HTTP/2 debug output
	// (GODEBUG=http2debug=2) would print request headers, X-SYNO-TOKEN included.
	transport.ForceAttemptHTTP2 = false
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	transport.Protocols = &protocols

	hint := cfg.CredentialsHint
	if hint == "" {
		hint = "set a username and password"
	}

	userAgent := cfg.UserAgent
	if userAgent == "" {
		userAgent = "terraform-provider-synology"
	}

	return &Client{
		base: base,
		http: &http.Client{
			Transport: transport,
			// A followed 307/308 would re-send the form body, password included,
			// to wherever DSM points. Redirects become errors instead.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		userAgent:   userAgent,
		timeout:     timeout,
		username:    cfg.Username,
		shapeDir:    cfg.ShapeDir,
		writePrefix: cfg.WritePrefix,

		writeSettings: cfg.WriteSettings,
		writeAllow:    cloneAllow(cfg.WriteAllow),

		sess: session{password: cfg.Password},

		credentialsHint: hint,

		log: cfg.Log,
	}, nil
}

// Endpoint returns the DSM origin the client talks to, as the configuration
// gave it, without a trailing slash.
func (c *Client) Endpoint() string {
	return c.base.String()
}

// Username returns the configured DSM account name.
func (c *Client) Username() string {
	return c.username
}

func cloneAllow(in map[string][]string) map[string][]string {
	out := make(map[string][]string, len(in))
	for class, names := range in {
		out[class] = slices.Clone(names)
	}

	return out
}
