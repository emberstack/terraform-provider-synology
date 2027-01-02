package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// Call runs method m with params p and decodes the reply's data into out,
// which may be nil. It signs in first unless m runs without a session.
//
// When DSM reports the session gone (106, 107, 119), a read is sent once more
// after a new sign-in. A write is never sent again: its outcome is unknown and
// has to be reconciled by reading.
func (c *Client) Call(ctx context.Context, m Method, p Params, out any) error {
	form := url.Values{}
	if err := encodeParams(m.Format, p, form); err != nil {
		return &RequestError{API: m.API, Method: m.Name, What: err.Error()}
	}

	ex, err := c.prepare(ctx, m, p)
	if err != nil {
		return err
	}

	ex.setForm(form)

	return c.sendInto(ctx, ex, out)
}

// exchange is one prepared request: everything but the session, which each
// attempt fills in.
type exchange struct {
	m       Method
	path    string
	version int
	// keys are the request's parameter names, for the shape recorder.
	keys []string
	// body builds the request body and its content type for one attempt.
	body func(sid Secret) ([]byte, string, error)
	// limit caps the response body; download marks a file download.
	limit    int
	download bool
	// token is sent with a method that needs no session but signs one out.
	token Secret
}

// setForm makes form, in DSM's envelope, the request body.
func (ex *exchange) setForm(form url.Values) {
	m, version := ex.m, ex.version

	ex.keys = requestKeys(m, form)
	ex.body = func(sid Secret) ([]byte, string, error) {
		return []byte(envelopeForm(m, version, sid, form).Encode()), formContentType, nil
	}
}

// prepare checks the write guard and resolves m against DSM's API list. Both
// happen before anything is sent, so their errors are marked as such.
func (c *Client) prepare(ctx context.Context, m Method, p Params) (exchange, error) {
	if err := c.guardWrite(m, p); err != nil {
		return exchange{}, err
	}

	path, version, err := c.resolve(ctx, m)
	if err != nil {
		return exchange{}, &NotSentError{API: m.API, Method: m.Name, Err: err}
	}

	return exchange{m: m, path: path, version: version, limit: maxResponseBytes}, nil
}

// send runs ex, signing in first unless the method needs no session, and
// hands DSM's reply to accept. When DSM reports the session gone, a read is
// sent once more after a new sign-in; a write is not.
func (c *Client) send(ctx context.Context, ex exchange, accept func(*http.Response, []byte) error) error {
	for attempt := 0; ; attempt++ {
		s := signedIn{token: ex.token}

		if !ex.m.NoSession {
			var err error
			if s, err = c.ensureSession(ctx); err != nil {
				return &NotSentError{API: ex.m.API, Method: ex.m.Name, Err: err}
			}
		}

		started := time.Now()
		resp, data, err := c.post(ctx, ex, s) //nolint:bodyclose // post reads the body into data and closes it.
		c.logCall(ctx, ex, attempt, started, resp, data, err)
		if err != nil {
			return err
		}

		c.recordShape(ctx, ex, resp, data)

		err = accept(resp, data)
		if ex.m.NoSession {
			return err
		}

		code := ErrorCode(err)

		switch {
		case isSessionCode(code):
			c.dropSession(s.gen)
		case ex.m.Kind == KindRead && attempt == 0 && slices.Contains(ex.m.SessionCodes, code):
			c.renewSession(s.gen)
			continue
		default:
			c.sessionWorked(s.gen)
			return err
		}

		if ex.m.Kind != KindRead || attempt > 0 {
			return err
		}
	}
}

// sendInto runs ex and decodes the envelope's data into out, which may be nil.
func (c *Client) sendInto(ctx context.Context, ex exchange, out any) error {
	return c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		data, err := decodeResponse(ex.m, ex.version, resp, body)
		if err != nil {
			return err
		}

		return decodeData(ex.m, data, out)
	})
}

// logCall hands the configured logger one line per request: API, method,
// version, attempt, HTTP status or failure, duration and reply size. Never a
// parameter, header or reply body.
func (c *Client) logCall(ctx context.Context, ex exchange, attempt int, started time.Time, resp *http.Response, data []byte, err error) {
	if c.log == nil {
		return
	}

	fields := map[string]any{
		"dsm_api":     ex.m.API,
		"dsm_method":  ex.m.Name,
		"dsm_version": ex.version,
		"attempt":     attempt + 1,
		"duration_ms": time.Since(started).Milliseconds(),
	}

	if resp != nil {
		fields["http_status"] = resp.StatusCode
		fields["reply_bytes"] = len(data)
	}

	var transportErr *TransportError
	if errors.As(err, &transportErr) {
		fields["transport_failure"] = string(transportErr.Cause)
	}

	c.log(ctx, "DSM call", fields)
}

// roundTrip sends form to a method that needs no session and returns the
// envelope's data.
func (c *Client) roundTrip(ctx context.Context, m Method, path string, version int, form url.Values) (json.RawMessage, error) {
	ex := exchange{m: m, path: path, version: version, limit: maxResponseBytes}
	ex.setForm(form)

	var data json.RawMessage

	err := c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		var err error
		data, err = decodeResponse(m, version, resp, body)

		return err
	})

	return data, err
}
