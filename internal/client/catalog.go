package client

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"
)

// APIInfo is one entry of SYNO.API.Info's reply.
type APIInfo struct {
	Path          string `json:"path"`
	MinVersion    int64  `json:"minVersion"`
	MaxVersion    int64  `json:"maxVersion"`
	RequestFormat string `json:"requestFormat"`
}

// Kind tells the client how to treat a method when the session is lost.
type Kind int

const (
	// KindWrite is never replayed: its outcome is reconciled by reading. It
	// is the zero value, so a method that forgets its kind is treated as a
	// write: guarded and never replayed.
	KindWrite Kind = iota
	// KindRead may be replayed after a new sign-in.
	KindRead
)

// Method describes one Web API method. The dsm packages declare one per
// method they call.
type Method struct {
	API  string
	Name string
	// Versions in order of preference; the first DSM advertises wins.
	Versions []int
	Format   Format
	Kind     Kind
	// NoSession marks methods that run without a sign-in.
	NoSession bool
	// Codes gives the meaning of the method's own DSM error codes. The
	// client knows the codes every API shares.
	Codes map[int]string
	// Checks are the write guard's rules for this method: while a write
	// prefix is set, a write is sent only when every check passes, and a
	// write that is not a settings write needs at least one check, other than
	// an optional or a leaf check, that identifies the object it changes.
	Checks []Check
	// SessionCookie sends the session id in DSM's id cookie as well as in
	// the request body, for handlers that do not read it from the body.
	SessionCookie bool
	// FieldsAfterFiles sends an upload's text fields after its file parts,
	// instead of before them.
	FieldsAfterFiles bool
	// Settings marks a write to a setting DSM keeps once rather than to a named
	// object. The write guard admits it only when settings writes are allowed,
	// and still runs its checks.
	Settings bool
	// Timeout bounds one attempt of this method instead of the provider's
	// timeout, for methods DSM answers only when long work is done, such as a
	// container build. The caller's context still bounds it.
	Timeout time.Duration
	// KeyedShapes names objects in the reply's data whose keys are ids or
	// names rather than fields, as dot paths from data ("" is data itself;
	// arrays are passed through). The reply-shape recorder records each as
	// one key, "*", holding the merge of its values, so recordings compare
	// across runs and never keep the ids.
	KeyedShapes []string
}

// cgiPath is the only shape of path the client sends a request to.
var cgiPath = regexp.MustCompile(`^[A-Za-z0-9_-]+\.cgi$`)

// methodInfo is SYNO.API.Info itself, bootstrapped with a fixed request: a raw
// form POST to query.cgi, which DSM answers without a session.
var methodInfo = Method{API: "SYNO.API.Info", Name: "query", Versions: []int{1}, Format: FormatRaw, Kind: KindRead, NoSession: true}

const infoPath = "query.cgi"

// loadCatalog returns DSM's API list, fetching it once per client. A failed
// fetch is not cached.
func (c *Client) loadCatalog(ctx context.Context) (map[string]APIInfo, error) {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()

	if c.catalog != nil {
		return c.catalog, nil
	}

	form := url.Values{}
	form.Set("query", "all")

	data, err := c.roundTrip(ctx, methodInfo, infoPath, 1, form)
	if err != nil {
		return nil, err
	}

	var catalog map[string]APIInfo
	if err := json.Unmarshal(data, &catalog); err != nil || catalog == nil {
		return nil, &UnexpectedReplyError{API: methodInfo.API, Method: methodInfo.Name, What: "API list does not have the expected shape"}
	}

	c.catalog = catalog

	return catalog, nil
}

// ReloadAPIs drops the cached API list, so the next call fetches it again:
// after installing a package, its APIs show only in a new list.
func (c *Client) ReloadAPIs(_ context.Context) {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()

	c.catalog = nil
}

// APIInfo returns the catalog entries for names, or every entry when names is
// empty. Names DSM does not offer are left out. It needs no sign-in.
func (c *Client) APIInfo(ctx context.Context, names []string) (map[string]APIInfo, error) {
	catalog, err := c.loadCatalog(ctx)
	if err != nil {
		return nil, err
	}

	if len(names) == 0 {
		return maps.Clone(catalog), nil
	}

	out := make(map[string]APIInfo, len(names))
	for _, name := range names {
		if info, ok := catalog[name]; ok {
			out[name] = info
		}
	}

	return out, nil
}

// resolve picks the path and version for m from the catalog. It fails closed
// on an unexpected path, a missing version or a request format other than the
// one m is encoded with.
func (c *Client) resolve(ctx context.Context, m Method) (string, int, error) {
	catalog, err := c.loadCatalog(ctx)
	if err != nil {
		return "", 0, err
	}

	info, ok := catalog[m.API]
	if !ok {
		return "", 0, &UnsupportedAPIError{API: m.API, Method: m.Name, Want: m.Versions}
	}

	if !cgiPath.MatchString(info.Path) {
		return "", 0, &UnexpectedReplyError{API: m.API, Method: m.Name, What: "DSM advertises a path that is not a bare .cgi name: " + strconv.Quote(info.Path)}
	}

	advertised := FormatRaw
	if info.RequestFormat == "JSON" {
		advertised = FormatJSON
	} else if info.RequestFormat != "" {
		return "", 0, &FormatMismatchError{API: m.API, Method: m.Name, Want: m.Format, Advertised: info.RequestFormat}
	}

	if advertised != m.Format {
		return "", 0, &FormatMismatchError{API: m.API, Method: m.Name, Want: m.Format, Advertised: info.RequestFormat}
	}

	idx := slices.IndexFunc(m.Versions, func(v int) bool {
		return int64(v) >= info.MinVersion && int64(v) <= info.MaxVersion
	})
	if idx < 0 {
		return "", 0, &UnsupportedAPIError{API: m.API, Method: m.Name, Want: m.Versions, Present: true, Min: info.MinVersion, Max: info.MaxVersion}
	}

	return info.Path, m.Versions[idx], nil
}
