package client

import (
	"net/url"
	"strings"
)

// CheckEndpoint returns why raw is not an endpoint the client accepts: an
// https or http origin without credentials, path or query.
func CheckEndpoint(raw string) error {
	_, err := parseEndpoint(raw)

	return err
}

// parseEndpoint's messages never quote raw: it may carry userinfo, which Go's
// parse error would show, and without a scheme the text before the first colon,
// a user name for one, reads as the scheme.
func parseEndpoint(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, &ConfigError{What: "endpoint is required"}
	}

	u, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil {
		return nil, &ConfigError{What: "endpoint is not a valid URL"}
	}

	// Go would send userinfo as a Basic Authorization header with every
	// request, and Endpoint, which is not secret, would return it.
	if u.User != nil {
		return nil, &ConfigError{What: "endpoint must not contain credentials"}
	}

	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, &ConfigError{What: "endpoint must start with https:// or http://"}
	}

	if u.Host == "" {
		return nil, &ConfigError{What: "endpoint has no host"}
	}

	// ForceQuery is a trailing "?", an empty query every request would carry.
	if u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return nil, &ConfigError{What: "endpoint must be an origin only, such as https://nas.example.com:5001"}
	}

	return u, nil
}
