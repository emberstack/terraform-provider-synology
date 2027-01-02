package client

import (
	"bytes"
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"strconv"
)

const formContentType = "application/x-www-form-urlencoded"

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

// envelopeForm returns form with the api, version and method fields, and the
// session id when there is one.
func envelopeForm(m Method, version int, sid Secret, form url.Values) url.Values {
	out := make(url.Values, len(form)+4)
	for k, v := range form {
		out[k] = v
	}

	out.Set("api", m.API)
	out.Set("version", strconv.Itoa(version))
	out.Set("method", m.Name)

	if !sid.IsZero() {
		out.Set("_sid", sid.reveal())
	}

	return out
}

// requestKeys lists the parameter names a request carries, envelope fields
// included. The parameters of a method with KeyedParams are ids or names:
// they are listed as one name, "*".
func requestKeys(m Method, form url.Values, extra ...string) []string {
	keys := []string{"api", "version", "method"}
	if !m.NoSession {
		keys = append(keys, "_sid")
	}

	if m.KeyedParams {
		if len(form) > 0 {
			keys = append(keys, "*")
		}

		return append(keys, extra...)
	}

	for k := range form {
		keys = append(keys, k)
	}

	return append(keys, extra...)
}

// decodeResponse checks the HTTP status and returns the envelope's data, or
// the error DSM reported.
func decodeResponse(m Method, version int, resp *http.Response, body []byte) (json.RawMessage, error) {
	api, method := m.API, m.Name

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, &HTTPError{API: api, Method: method, StatusCode: resp.StatusCode, Redirect: true}
	case resp.StatusCode == http.StatusBadRequest && api == methodInfo.API && resp.Request.URL.Scheme == "http":
		// The API list is a client's first request, so this is where plain HTTP
		// to a port that serves HTTPS shows: the web server refuses it itself,
		// with an HTML page that is no crashed handler.
		return nil, &HTTPError{API: api, Method: method, StatusCode: resp.StatusCode, PlainHTTP: true}
	case isHTML(resp, body):
		return nil, &CrashError{API: api, Method: method, StatusCode: resp.StatusCode}
	case !isSuccess(resp):
		return nil, &HTTPError{API: api, Method: method, StatusCode: resp.StatusCode}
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

func isSuccess(resp *http.Response) bool {
	return resp.StatusCode >= 200 && resp.StatusCode <= 299
}

func isHTML(resp *http.Response, body []byte) bool {
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil && mediaType == "text/html" {
		return true
	}

	return bytes.HasPrefix(bytes.TrimSpace(body), []byte("<"))
}
