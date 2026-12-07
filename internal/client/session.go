package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// maxSessionDrops bounds how often the client signs in again after DSM drops
// the session with no successful call in between, so a session that dies on
// every call cannot become a sign-in storm.
const maxSessionDrops = 3

// The sign-in methods. Auth v7 is the latest DSM 7 offers; on DSM 7.4.1 a v6
// session is refused SYNO.Core.User create with 105, a v7 session is not.
var (
	methodLogin  = Method{API: "SYNO.API.Auth", Name: "login", Versions: []int{7}, Format: FormatRaw, Kind: KindRead, NoSession: true}
	methodLogout = Method{API: "SYNO.API.Auth", Name: "logout", Versions: []int{7}, Format: FormatRaw, Kind: KindRead, NoSession: true}
)

type session struct {
	mu      sync.Mutex
	name    string
	gen     uint64
	sid     Secret
	token   Secret
	latched error
	drops   int
}

// ensure returns a live session, signing in if there is none. Concurrent
// callers wait for one sign-in. A rejected sign-in is latched: every later
// call fails with the same error, so a wrong password cannot turn into one
// failed sign-in per resource.
func (c *Client) ensure(ctx context.Context) (uint64, Secret, Secret, error) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.latched != nil {
		return 0, Secret{}, Secret{}, c.sess.latched
	}

	if !c.sess.sid.IsZero() {
		return c.sess.gen, c.sess.sid, c.sess.token, nil
	}

	if c.username == "" || c.password.IsZero() {
		return 0, Secret{}, Secret{}, &ConfigError{What: "DSM credentials are not set: " + c.credentialsHint}
	}

	if c.sess.name == "" {
		c.sess.name = newSessionName()
	}

	sid, token, err := c.login(ctx, c.sess.name)
	if err != nil {
		var authErr *AuthError
		if errors.As(err, &authErr) {
			c.sess.latched = err
		}

		return 0, Secret{}, Secret{}, err
	}

	c.sess.gen++
	c.sess.sid = sid
	c.sess.token = token
	register(c)

	return c.sess.gen, sid, token, nil
}

// invalidate drops the session of generation gen after DSM reported it gone.
// A later generation means another caller already signed in again. After more
// than maxSessionDrops drops in a row the client stops signing in.
func (c *Client) invalidate(gen uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.gen != gen || c.sess.sid.IsZero() {
		return
	}

	c.sess.sid = Secret{}
	c.sess.token = Secret{}
	c.sess.drops++

	if c.sess.drops > maxSessionDrops {
		c.sess.latched = &SessionLostError{Drops: c.sess.drops}
	}
}

// sessionWorked records that a call on generation gen got an answer that was
// not a session error, which ends a run of drops.
func (c *Client) sessionWorked(gen uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.gen == gen {
		c.sess.drops = 0
	}
}

func (c *Client) login(ctx context.Context, name string) (Secret, Secret, error) {
	path, version, err := c.resolve(ctx, methodLogin)
	if err != nil {
		return Secret{}, Secret{}, err
	}

	form := url.Values{}
	form.Set("account", c.username)
	form.Set("passwd", c.password.reveal())
	form.Set("session", name)
	form.Set("format", "sid")
	form.Set("enable_syno_token", "yes")

	data, err := c.roundTrip(ctx, methodLogin, path, version, form)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && isAuthCode(apiErr.Code) {
			return Secret{}, Secret{}, &AuthError{Username: c.username, Code: apiErr.Code}
		}

		return Secret{}, Secret{}, err
	}

	// The reply also carries a device_id DSM issues unasked; it is never
	// kept.
	var reply struct {
		SID       string `json:"sid"`
		SynoToken string `json:"synotoken"`
	}
	if err := json.Unmarshal(data, &reply); err != nil || reply.SID == "" {
		return Secret{}, Secret{}, &UnexpectedReplyError{API: methodLogin.API, Method: methodLogin.Name, What: "sign-in reply has no session id"}
	}

	return NewSecret(reply.SID), NewSecret(reply.SynoToken), nil
}

func isAuthCode(code int) bool {
	return (code >= 400 && code <= 411) || code == 499
}

// Close signs the session out. Errors are returned but harmless: DSM expires
// idle sessions on its own.
func (c *Client) Close(ctx context.Context) error {
	c.sess.mu.Lock()
	sid, token, name := c.sess.sid, c.sess.token, c.sess.name
	c.sess.sid = Secret{}
	c.sess.token = Secret{}
	c.sess.mu.Unlock()

	if sid.IsZero() {
		return nil
	}

	unregister(c)

	path, version, err := c.resolve(ctx, methodLogout)
	if err != nil {
		return err
	}

	form := url.Values{}
	form.Set("session", name)
	form.Set("_sid", sid.reveal())

	ex := exchange{m: methodLogout, path: path, version: version, limit: maxResponseBytes, keys: requestKeys(methodLogout, form), token: token}
	ex.body = func(string) ([]byte, string, error) {
		return []byte(envelopeForm(methodLogout, version, "", form).Encode()), formContentType, nil
	}

	return c.send(ctx, ex, func(resp *http.Response, body []byte) error {
		_, err := decodeResponse(methodLogout, version, resp, body)
		return err
	})
}

// newSessionName returns a session name unique to this client, so sessions of
// parallel Terraform processes never interrupt each other.
func newSessionName() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)

	return "terraform-provider-synology-" + hex.EncodeToString(b)
}

// registry tracks clients with a session so the plugin can sign them out
// before it exits.
var registry struct {
	mu      sync.Mutex
	clients map[*Client]struct{}
}

func register(c *Client) {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	if registry.clients == nil {
		registry.clients = map[*Client]struct{}{}
	}

	registry.clients[c] = struct{}{}
}

func unregister(c *Client) {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	delete(registry.clients, c)
}

// CloseAll signs out every client that signed in, in parallel, within
// timeout. Errors are ignored.
func CloseAll(timeout time.Duration) {
	registry.mu.Lock()
	clients := make([]*Client, 0, len(registry.clients))
	for c := range registry.clients {
		clients = append(clients, c)
	}
	registry.clients = nil
	registry.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() { _ = c.Close(ctx) })
	}
	wg.Wait()
}
