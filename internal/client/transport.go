package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sync/atomic"
	"syscall"
)

// envelope is the wrapper DSM puts around every Web API response.
type envelope struct {
	Success *bool           `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   *struct {
		Code int `json:"code"`
		// Errors is a per-path list on File Station, but an object on
		// others (the 2FA login answer), so it is decoded leniently.
		Errors json.RawMessage `json:"errors"`
	} `json:"error"`
}

// post sends body to /webapi/<path> and reads at most limit bytes of the
// reply. The URL never carries a query string. token, when set, travels in the
// X-SYNO-TOKEN header, and cookieSID in the id cookie. One attempt is bounded
// by m's timeout, or the provider's.
func (c *Client) post(ctx context.Context, m Method, path string, body []byte, contentType, token, cookieSID string, limit int) (*http.Response, []byte, error) {
	api, method := m.API, m.Name

	timeout := c.timeout
	if m.Timeout > 0 {
		timeout = m.Timeout
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// JoinPath takes escaped path text. resolve only lets a bare .cgi name
	// through, which escaping leaves as it is.
	endpoint := c.base.JoinPath("webapi", url.PathEscape(path))
	if endpoint.RawQuery != "" {
		return nil, nil, &RequestError{API: api, Method: method, What: "request URL has a query string"}
	}

	// sent turns true once the whole request was written: from then on DSM
	// may have acted on it.
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) }}

	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, &RequestError{API: api, Method: method, What: "cannot build the request"}
	}

	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	if token != "" {
		req.Header.Set("X-SYNO-TOKEN", token)
	}

	if cookieSID != "" {
		req.Header.Set("Cookie", "id="+cookieSID)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, newTransportError(api, method, err, sent.Load())
	}
	// The body is read in full below; a close error after that changes nothing.
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, nil, newTransportError(api, method, err, true)
	}

	if len(data) > limit {
		return nil, nil, &UnexpectedReplyError{API: api, Method: method, What: "response larger than " + SizeText(limit)}
	}

	return resp, data, nil
}

// decodeResponse checks the HTTP status and returns the envelope's data, or
// the error DSM reported.
func decodeResponse(m Method, version int, resp *http.Response, body []byte) (json.RawMessage, error) {
	api, method := m.API, m.Name

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, &HTTPError{API: api, Method: method, StatusCode: resp.StatusCode, Redirect: true}
	}

	looksHTML := isHTML(resp, body)

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		if looksHTML {
			return nil, &CrashError{API: api, Method: method, StatusCode: resp.StatusCode}
		}

		return nil, &HTTPError{API: api, Method: method, StatusCode: resp.StatusCode}
	}

	if looksHTML {
		return nil, &CrashError{API: api, Method: method, StatusCode: resp.StatusCode}
	}

	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &UnexpectedReplyError{API: api, Method: method, What: "response is not a DSM envelope"}
	}

	if env.Success == nil {
		return nil, &UnexpectedReplyError{API: api, Method: method, What: "envelope has no success field"}
	}

	if !*env.Success {
		apiErr := &APIError{API: api, Method: method, Version: version}
		if env.Error != nil {
			apiErr.Code = env.Error.Code
			apiErr.Meaning = codeMeaning(m, env.Error.Code)

			var list []struct {
				Code int `json:"code"`
			}
			if json.Unmarshal(env.Error.Errors, &list) == nil {
				for _, e := range list {
					apiErr.Inner = append(apiErr.Inner, e.Code)
				}
			}
		}

		return nil, apiErr
	}

	return env.Data, nil
}

func isHTML(resp *http.Response, body []byte) bool {
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil && mediaType == "text/html" {
		return true
	}

	return bytes.HasPrefix(bytes.TrimSpace(body), []byte("<"))
}

func newTransportError(api, method string, err error, sent bool) *TransportError {
	cause, timeout := classifyTransport(err)

	return &TransportError{API: api, Method: method, Cause: cause, Timeout: timeout, Sent: sent}
}

func classifyTransport(err error) (string, bool) {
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
		return "tls-pin", false
	case errors.As(err, &hostErr):
		return "x509-hostname", false
	case errors.As(err, &authErr):
		return "x509-unknown-authority", false
	case errors.As(err, &invalidErr), errors.As(err, &certErr):
		return "x509-other", false
	case errors.As(err, &recordErr):
		return "not-tls", false
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout", true
	case errors.Is(err, context.Canceled):
		return "canceled", false
	case errors.As(err, &dnsErr):
		return "dns", false
	case errors.As(err, &opErr) && opErr.Op == "dial":
		return "connect", false
	case errors.Is(err, syscall.ECONNRESET):
		return "reset", false
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "eof", false
	default:
		return "other", false
	}
}
