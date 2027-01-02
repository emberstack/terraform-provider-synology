package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	// signIn is the sign-in in progress, shared by every caller that needs
	// one. mu guards the fields below, and is never held during a request.
	signIn Flight[signedIn]

	mu sync.Mutex
	// password is the account's, and passwordGen numbers the ones the client
	// has held: AdoptPassword replaces it.
	password    Secret
	passwordGen uint64
	name        string
	current     signedIn
	// refusal ends signing in for the client's lifetime: DSM rejected the
	// account (AuthError), or dropped the session too often (SessionLostError).
	refusal error
	drops   int
	// renewed are sessions renewSession left that DSM still holds: Close
	// signs them out, since other calls may still be running on them.
	renewed []signedIn
}

// signedIn is one session with DSM: the zero value is none. gen numbers the
// client's sessions.
type signedIn struct {
	gen   uint64
	sid   Secret
	token Secret
}

// ensureSession returns a live session, signing in if there is none. Callers
// that arrive during a sign-in share its result. A rejected sign-in is kept:
// every later call fails with the same error, so a wrong password cannot turn
// into one failed sign-in per resource.
func (c *Client) ensureSession(ctx context.Context) (signedIn, error) {
	if s, err := c.liveSession(); err != nil || !s.sid.IsZero() {
		return s, err
	}

	if password, _ := c.currentPassword(); c.username == "" || password.IsZero() {
		return signedIn{}, &ConfigError{What: "DSM credentials are not set: " + c.credentialsHint}
	}

	s, err := c.sess.signIn.Do(ctx, c.startSession)

	return s, waitError(methodLogin, err)
}

// currentPassword returns the account's password and its number.
func (c *Client) currentPassword() (Secret, uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	return c.sess.password, c.sess.passwordGen
}

// AdoptPassword makes password the one the client signs in and confirms with
// from now on. Call it once DSM acknowledged a new password for the account
// the client signs in with. The session stays, and what DSM refused the old
// password no longer counts.
func (c *Client) AdoptPassword(password Secret) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	c.sess.password = password
	c.sess.passwordGen++

	var authErr *AuthError
	if errors.As(c.sess.refusal, &authErr) {
		c.sess.refusal = nil
	}
}

// liveSession returns the session, or the zero value when there is none, and
// the error that ended signing in, if one did.
func (c *Client) liveSession() (signedIn, error) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.refusal != nil {
		return signedIn{}, c.sess.refusal
	}

	if c.sess.current.sid.IsZero() {
		return signedIn{}, nil
	}

	return c.sess.current, nil
}

// startSession signs in, unless a sign-in that ended since the caller looked
// settled the matter.
func (c *Client) startSession(ctx context.Context) (signedIn, error) {
	if s, err := c.liveSession(); err != nil || !s.sid.IsZero() {
		return s, err
	}

	c.sess.mu.Lock()
	if c.sess.name == "" {
		c.sess.name = newSessionName()
	}
	name := c.sess.name
	c.sess.mu.Unlock()

	// Registered before DSM can open the session, so CloseAll ends one whose
	// sign-in it finds in progress.
	register(c)

	password, passwordGen := c.currentPassword()
	sid, token, err := c.login(ctx, name, password)

	// A password replaced during the sign-in was refused as the old one, which
	// says nothing of the new one: that one gets a sign-in too, once.
	var authErr *AuthError
	if errors.As(err, &authErr) {
		if next, gen := c.currentPassword(); gen != passwordGen {
			passwordGen = gen
			sid, token, err = c.login(ctx, name, next)
		}
	}

	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if err != nil {
		unregister(c)

		if errors.As(err, &authErr) && c.sess.passwordGen == passwordGen {
			c.sess.refusal = err
		}

		return signedIn{}, err
	}

	c.sess.current = signedIn{gen: c.sess.current.gen + 1, sid: sid, token: token}

	return c.sess.current, nil
}

// endSession forgets the session, keeping its number. The caller holds
// c.sess.mu.
func (c *Client) endSession() {
	c.sess.current = signedIn{gen: c.sess.current.gen}
}

// dropSession forgets the session of generation gen after DSM reported it
// gone. A later generation means another caller already signed in again. After
// more than maxSessionDrops drops in a row the client stops signing in.
func (c *Client) dropSession(gen uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.current.gen != gen || c.sess.current.sid.IsZero() {
		return
	}

	c.endSession()
	c.sess.drops++

	if c.sess.drops > maxSessionDrops {
		c.sess.refusal = &SessionLostError{Drops: c.sess.drops}
	}
}

// renewSession forgets the session of generation gen, so that the next call
// signs in afresh, without counting it as dropped: DSM refused a read on it,
// and may serve a new one. A later generation means another caller already
// signed in again.
func (c *Client) renewSession(gen uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.current.gen == gen && !c.sess.current.sid.IsZero() {
		c.sess.renewed = append(c.sess.renewed, c.sess.current)
		c.endSession()
	}
}

// sessionWorked records that a call on generation gen got an answer that was
// not a session error, which ends a run of drops.
func (c *Client) sessionWorked(gen uint64) {
	c.sess.mu.Lock()
	defer c.sess.mu.Unlock()

	if c.sess.current.gen == gen {
		c.sess.drops = 0
	}
}

func (c *Client) login(ctx context.Context, name string, password Secret) (Secret, Secret, error) {
	path, version, err := c.resolve(ctx, methodLogin)
	if err != nil {
		return Secret{}, Secret{}, err
	}

	form := url.Values{}
	form.Set("account", c.username)
	form.Set("passwd", password.reveal())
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

// Close signs the session out, after waiting for a sign-in in progress while
// ctx lasts. Errors are returned but harmless: DSM expires idle sessions on its
// own.
func (c *Client) Close(ctx context.Context) error {
	if err := c.sess.signIn.Wait(ctx); err != nil {
		return waitError(methodLogin, err)
	}

	c.sess.mu.Lock()
	s, name, renewed := c.sess.current, c.sess.name, c.sess.renewed
	c.endSession()
	c.sess.renewed = nil
	if !s.sid.IsZero() {
		// Under the lock: a sign-in that starts after it registers the client
		// again, and that has to last.
		unregister(c)
	}
	c.sess.mu.Unlock()

	var err error
	if !s.sid.IsZero() {
		err = c.logout(ctx, name, s)
	}

	// A renewed session is signed out as a courtesy: DSM ends it in time
	// anyway, so its answer is not reported.
	for _, old := range renewed {
		_ = c.logout(ctx, name, old)
	}

	return err
}

// logout signs the session s, of the client's session name, out.
func (c *Client) logout(ctx context.Context, name string, s signedIn) error {
	path, version, err := c.resolve(ctx, methodLogout)
	if err != nil {
		return err
	}

	form := url.Values{}
	form.Set("session", name)
	form.Set("_sid", s.sid.reveal())

	ex := exchange{m: methodLogout, path: path, version: version, limit: maxResponseBytes, token: s.token}
	ex.setForm(form)

	return c.sendInto(ctx, ex, nil)
}

// newSessionName returns a session name unique to this client, so sessions of
// parallel Terraform processes never interrupt each other.
func newSessionName() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)

	return "terraform-provider-synology-" + hex.EncodeToString(b)
}

// registry tracks clients with a session, or signing in, so the plugin can
// sign them out before it exits.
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

// CloseAll signs out every client that signed in or is signing in, in
// parallel, within timeout. Errors are ignored.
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
