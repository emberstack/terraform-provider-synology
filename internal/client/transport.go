package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
)

// post makes one attempt at ex and reads the reply. The session's token
// travels in the X-SYNO-TOKEN header, and its id in the body and, for a method
// that wants it, in the id cookie. The attempt is bounded by the provider's
// timeout, or the method's when that is longer.
func (c *Client) post(ctx context.Context, ex exchange, s signedIn) (*http.Response, []byte, error) {
	m := ex.m

	body, contentType, err := ex.body(s.sid)
	if err != nil {
		return nil, nil, &RequestError{API: m.API, Method: m.Name, What: "cannot build the request body"}
	}

	ctx, cancel := context.WithTimeout(ctx, max(c.timeout, m.Timeout))
	defer cancel()

	// JoinPath takes escaped path text. resolve only lets a bare .cgi name
	// through, which escaping leaves as it is.
	endpoint := c.base.JoinPath("webapi", url.PathEscape(ex.path))

	// sent turns true once the whole request was written: from then on DSM
	// may have acted on it.
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) }}

	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, &RequestError{API: m.API, Method: m.Name, What: "cannot build the request"}
	}

	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if !s.token.IsZero() {
		req.Header.Set("X-SYNO-TOKEN", s.token.reveal())
	}

	if m.SessionCookie && !s.sid.IsZero() {
		req.Header.Set("Cookie", "id="+s.sid.reveal())
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, newTransportError(m, err, sent.Load())
	}
	// The body is read in full below; a close error after that changes nothing.
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(ex.limit)+1))
	if err != nil {
		return nil, nil, newTransportError(m, err, true)
	}

	if len(data) > ex.limit {
		return nil, nil, &UnexpectedReplyError{API: m.API, Method: m.Name, What: "response larger than " + SizeText(ex.limit)}
	}

	return resp, data, nil
}

// TransportCause is the category of a failure below HTTP.
type TransportCause string

const (
	CausePinMismatch      TransportCause = "tls-pin"
	CauseHostname         TransportCause = "x509-hostname"
	CauseUnknownAuthority TransportCause = "x509-unknown-authority"
	CauseCertificate      TransportCause = "x509-other"
	CauseNotTLS           TransportCause = "not-tls"
	CauseTimeout          TransportCause = "timeout"
	CauseCanceled         TransportCause = "canceled"
	CauseDNS              TransportCause = "dns"
	CauseConnect          TransportCause = "connect"
	CauseReset            TransportCause = "reset"
	CauseEOF              TransportCause = "eof"
	CauseOther            TransportCause = "other"
)

func newTransportError(m Method, err error, sent bool) *TransportError {
	return &TransportError{API: m.API, Method: m.Name, Cause: classifyTransport(err), Sent: sent}
}

// waitError is err, or, when a caller's context ended while it waited for a
// request m that callers share, the TransportError the caller's own request
// would have failed with.
func waitError(m Method, err error) error {
	//nolint:errorlint // Flight.Do returns a context's own error unwrapped; a request's failure is one of the client's types.
	if err == context.Canceled || err == context.DeadlineExceeded {
		return newTransportError(m, err, false)
	}

	return err
}

func classifyTransport(err error) TransportCause {
	var (
		hostErr    x509.HostnameError
		authErr    x509.UnknownAuthorityError
		certErr    *tls.CertificateVerificationError
		dnsErr     *net.DNSError
		opErr      *net.OpError
		netErr     net.Error
		recordErr  tls.RecordHeaderError
		invalidErr x509.CertificateInvalidError
		pinErr     pinMismatchError
	)

	switch {
	case errors.As(err, &pinErr):
		return CausePinMismatch
	case errors.As(err, &hostErr):
		return CauseHostname
	case errors.As(err, &authErr):
		return CauseUnknownAuthority
	case errors.As(err, &invalidErr), errors.As(err, &certErr):
		return CauseCertificate
	case errors.As(err, &recordErr), errors.Is(err, http.ErrSchemeMismatch):
		return CauseNotTLS
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return CauseTimeout
	case errors.Is(err, context.Canceled):
		return CauseCanceled
	case errors.As(err, &dnsErr):
		return CauseDNS
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return CauseConnect
	case isReset(err):
		return CauseReset
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return CauseEOF
	default:
		return CauseOther
	}
}
