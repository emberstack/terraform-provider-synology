package client

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"sync"
)

// APIInfo is one entry of SYNO.API.Info's reply.
type APIInfo struct {
	Path          string `json:"path"`
	MinVersion    int64  `json:"minVersion"`
	MaxVersion    int64  `json:"maxVersion"`
	RequestFormat string `json:"requestFormat"`
}

// cgiPath is the only shape of path the client sends a request to.
var cgiPath = regexp.MustCompile(`^[A-Za-z0-9_-]+\.cgi$`)

// methodInfo is SYNO.API.Info itself, bootstrapped with a fixed request: a raw
// form POST to query.cgi, which DSM answers without a session.
var methodInfo = Method{API: "SYNO.API.Info", Name: "query", Versions: []int{1}, Format: FormatRaw, Kind: KindRead, NoSession: true}

const infoPath = "query.cgi"

// apiList is DSM's API list, fetched once per client.
type apiList struct {
	fetch Flight[map[string]APIInfo]

	// mu guards the fields below, and is never held during a request.
	mu      sync.Mutex
	entries map[string]APIInfo
	// reloads counts ReloadAPIs calls, so that a fetch that began before one
	// does not store the list it made obsolete.
	reloads int
}

func (l *apiList) cached() (entries map[string]APIInfo, reloads int) {
	l.mu.Lock()
	defer l.mu.Unlock()

	return l.entries, l.reloads
}

// loadAPIList returns DSM's API list, fetching it when the client has none.
// Callers that arrive during a fetch share its result; a failed fetch is not
// kept.
func (c *Client) loadAPIList(ctx context.Context) (map[string]APIInfo, error) {
	if entries, _ := c.apis.cached(); entries != nil {
		return entries, nil
	}

	entries, err := c.apis.fetch.Do(ctx, c.fetchAPIList)

	return entries, waitError(methodInfo, err)
}

func (c *Client) fetchAPIList(ctx context.Context) (map[string]APIInfo, error) {
	entries, reloads := c.apis.cached()
	if entries != nil {
		return entries, nil
	}

	form := url.Values{}
	form.Set("query", "all")

	data, err := c.roundTrip(ctx, methodInfo, infoPath, 1, form)
	if err != nil {
		return nil, err
	}

	if err := json.Unmarshal(data, &entries); err != nil || entries == nil {
		return nil, &UnexpectedReplyError{API: methodInfo.API, Method: methodInfo.Name, What: "API list does not have the expected shape"}
	}

	c.apis.mu.Lock()
	defer c.apis.mu.Unlock()

	if c.apis.reloads == reloads {
		c.apis.entries = entries
	}

	return entries, nil
}

// ReloadAPIs drops the cached API list, so the next call fetches it again:
// after installing a package, its APIs show only in a new list.
func (c *Client) ReloadAPIs() {
	c.apis.mu.Lock()
	defer c.apis.mu.Unlock()

	c.apis.entries = nil
	c.apis.reloads++
	c.apis.fetch.Forget()
}

// APIInfo returns the API list's entries for names, or every entry when names
// is empty. Names DSM does not offer are left out. It needs no sign-in.
func (c *Client) APIInfo(ctx context.Context, names []string) (map[string]APIInfo, error) {
	entries, err := c.loadAPIList(ctx)
	if err != nil {
		return nil, err
	}

	if len(names) == 0 {
		return maps.Clone(entries), nil
	}

	out := make(map[string]APIInfo, len(names))
	for _, name := range names {
		if info, ok := entries[name]; ok {
			out[name] = info
		}
	}

	return out, nil
}

// resolve picks the path and version for m from the API list. It fails closed
// on an unexpected path, a missing version or a request format other than the
// one m is encoded with.
func (c *Client) resolve(ctx context.Context, m Method) (string, int, error) {
	entries, err := c.loadAPIList(ctx)
	if err != nil {
		return "", 0, err
	}

	info, ok := entries[m.API]
	if !ok {
		return "", 0, &UnsupportedAPIError{API: m.API, Method: m.Name, Want: m.Versions}
	}

	if !cgiPath.MatchString(info.Path) {
		return "", 0, &UnexpectedReplyError{API: m.API, Method: m.Name, What: "DSM advertises a path that is not a bare .cgi name"}
	}

	advertised := FormatRaw
	if info.RequestFormat == "JSON" {
		advertised = FormatJSON
	}

	if advertised != m.Format || (info.RequestFormat != "" && info.RequestFormat != "JSON") {
		return "", 0, &FormatMismatchError{API: m.API, Method: m.Name, Want: m.Format}
	}

	idx := slices.IndexFunc(m.Versions, func(v int) bool {
		return int64(v) >= info.MinVersion && int64(v) <= info.MaxVersion
	})
	if idx < 0 {
		return "", 0, &UnsupportedAPIError{API: m.API, Method: m.Name, Want: m.Versions, Present: true, Min: info.MinVersion, Max: info.MaxVersion}
	}

	return info.Path, m.Versions[idx], nil
}
