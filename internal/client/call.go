package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
)

const formContentType = "application/x-www-form-urlencoded"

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

	ex.keys = requestKeys(m, form)
	ex.body = func(sid string) ([]byte, string, error) {
		return []byte(envelopeForm(m, ex.version, sid, form).Encode()), formContentType, nil
	}

	return c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		data, err := decodeResponse(m, ex.version, resp, body)
		if err != nil {
			return err
		}

		return decodeData(m, data, out)
	})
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
	body func(sid string) ([]byte, string, error)
	// limit caps the response body; download marks a file download.
	limit    int
	download bool
	// token is sent with a method that needs no session but signs one out.
	token Secret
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
		var (
			gen        uint64
			sid, token Secret
		)

		if ex.m.NoSession {
			token = ex.token
		} else {
			var err error

			gen, sid, token, err = c.ensure(ctx)
			if err != nil {
				return &NotSentError{API: ex.m.API, Method: ex.m.Name, Err: err}
			}
		}

		body, contentType, err := ex.body(sid.reveal())
		if err != nil {
			return &RequestError{API: ex.m.API, Method: ex.m.Name, What: "cannot build the request body"}
		}

		cookie := ""
		if ex.m.SessionCookie {
			cookie = sid.reveal()
		}

		started := time.Now()
		resp, data, err := c.post(ctx, ex.m, ex.path, body, contentType, token.reveal(), cookie, ex.limit) //nolint:bodyclose // post reads the body into data and closes it.
		c.logCall(ctx, ex, attempt, started, resp, data, err)
		if err != nil {
			return err
		}

		var dl *downloadShape
		if ex.download {
			dl = newDownloadShape(resp)
		}

		c.recordShape(ex.m.API, ex.m.Name, ex.version, resp.StatusCode, ex.keys, data, dl, ex.m.KeyedShapes)

		err = accept(resp, data)
		if ex.m.NoSession {
			return err
		}

		if !isSessionCode(ErrorCode(err)) {
			c.sessionWorked(gen)
			return err
		}

		c.invalidate(gen)

		if ex.m.Kind != KindRead || attempt > 0 {
			return err
		}
	}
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
		fields["transport_failure"] = transportErr.Cause
	}

	c.log(ctx, "DSM call", fields)
}

// roundTrip sends form to a method that needs no session and returns the
// envelope's data.
func (c *Client) roundTrip(ctx context.Context, m Method, path string, version int, form url.Values) (json.RawMessage, error) {
	var data json.RawMessage

	ex := exchange{m: m, path: path, version: version, limit: maxResponseBytes, keys: requestKeys(m, form)}
	ex.body = func(string) ([]byte, string, error) {
		return []byte(envelopeForm(m, version, "", form).Encode()), formContentType, nil
	}

	err := c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		var err error
		data, err = decodeResponse(m, version, resp, body)

		return err
	})

	return data, err
}

// envelopeForm returns form with the api, version and method fields, and the
// session id when there is one.
func envelopeForm(m Method, version int, sid string, form url.Values) url.Values {
	out := make(url.Values, len(form)+4)
	for k, v := range form {
		out[k] = v
	}

	out.Set("api", m.API)
	out.Set("version", strconv.Itoa(version))
	out.Set("method", m.Name)

	if sid != "" {
		out.Set("_sid", sid)
	}

	return out
}

// requestKeys lists the parameter names a request carries, envelope fields
// included.
func requestKeys(m Method, form url.Values, extra ...string) []string {
	keys := []string{"api", "version", "method"}
	if !m.NoSession {
		keys = append(keys, "_sid")
	}

	for k := range form {
		keys = append(keys, k)
	}

	return append(keys, extra...)
}

// decodeData decodes an envelope's data into out, which may be nil.
func decodeData(m Method, data json.RawMessage, out any) error {
	if out == nil || len(data) == 0 || string(data) == "null" {
		return nil
	}

	if err := json.Unmarshal(data, out); err != nil {
		return &UnexpectedReplyError{API: m.API, Method: m.Name, What: "data does not have the expected shape"}
	}

	return nil
}

// CheckNASPath returns why p is not a NAS path the provider sends, or "": it
// must be absolute and clean, without a backslash or NUL, and name at least a
// shared folder. Its first segment is the shared folder.
func CheckNASPath(p string) string {
	switch {
	case !strings.HasPrefix(p, "/") || path.Clean(p) != p:
		return "must be an absolute, clean path such as /share/folder, without a trailing slash"
	case strings.ContainsAny(p, "\\\x00"):
		return "must not contain a backslash or NUL"
	case p == "/":
		return "must name a shared folder"
	}

	return ""
}

// NASPathSegments splits a path CheckNASPath accepts into its segments, the
// shared folder first.
func NASPathSegments(p string) []string {
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// checkLeaf returns why name cannot be a single file or folder name, or "".
func checkLeaf(name string) string {
	switch {
	case name == "" || name == "." || name == "..":
		return "is not a file or folder name"
	case strings.ContainsAny(name, "/\\\x00"):
		return "contains a slash, backslash or NUL"
	}

	return ""
}
