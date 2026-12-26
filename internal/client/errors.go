package client

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Every error type here renders API and method names, DSM codes, fixed text
// and, where it helps, the name of the account or object involved. None
// carries a secret, a URL or text from a response, so their messages are safe
// to show in diagnostics and logs.

// commonErrorCodes are the codes every DSM Web API shares.
var commonErrorCodes = map[int]string{
	100: "unknown error",
	101: "no parameter of API, method or version",
	102: "the requested API does not exist",
	103: "the requested method does not exist",
	104: "the requested version does not support the functionality",
	105: "the signed-in session does not have permission",
	106: "session timeout",
	107: "session interrupted by duplicate sign-in",
	108: "failed to upload the file",
	109: "the network connection is unstable or the system is busy",
	110: "the network connection is unstable or the system is busy",
	111: "the network connection is unstable or the system is busy",
	114: "lost parameters for this API",
	115: "not allowed to upload a file",
	116: "not allowed to perform this operation on a demo site",
	117: "the network connection is unstable or the system is busy",
	118: "the network connection is unstable or the system is busy",
	119: "invalid session",
	150: "request source IP does not match the sign-in IP",
}

// authErrorCodes are SYNO.API.Auth sign-in codes.
var authErrorCodes = map[int]string{
	400: "no such account or incorrect password",
	401: "account disabled",
	402: "permission denied",
	403: "this account requires 2-factor authentication, and the provider supports accounts without 2FA only",
	404: "2-factor authentication code rejected",
	405: "app portal incorrect",
	406: "2-factor authentication is enforced for this account; exclude it from enforcement in Control Panel > Security > Account",
	407: "this IP address is blocked by Auto Block",
	408: "password expired and cannot be changed",
	409: "password expired",
	410: "password must be changed",
	411: "account locked by Account Protection",
}

// CodeNoPermission is DSM's answer to a call the signed-in account may not
// make. Every method the provider calls with a session needs administrator
// rights, so for those it means the account is not an administrator.
const CodeNoPermission = 105

// notAdministrator is what CodeNoPermission means on a call with a session,
// unless the method's own table says otherwise.
const notAdministrator = "the signed-in account lacks permission for this call; the provider's DSM account must be a member of the administrators group"

// codeMeaning returns what code means for m: the method's own table first,
// then, for a call with a session, the administrator requirement behind
// CodeNoPermission, then the codes every API shares.
func codeMeaning(m Method, code int) string {
	if text, ok := m.Codes[code]; ok {
		return text
	}

	if code == CodeNoPermission && !m.NoSession {
		return notAdministrator
	}

	return commonErrorCodes[code]
}

// isSessionCode reports the codes that mean the session is gone, after which
// a new sign-in may help.
func isSessionCode(code int) bool {
	return code == 106 || code == 107 || code == 119
}

// isUnsettledCode reports the shared codes that do not say what became of the
// request: unknown error, unstable or busy, and session loss, which DSM is
// expected to report before acting but may not.
func isUnsettledCode(code int) bool {
	switch code {
	case 100, 109, 110, 111, 117, 118:
		return true
	}

	return isSessionCode(code)
}

// APIError is a DSM response with success=false.
type APIError struct {
	API     string
	Method  string
	Version int
	Code    int
	// Meaning is what the code means for this method, when known.
	Meaning string
	// Inner holds the codes of the error's errors list, which some APIs
	// (File Station among them) use to say why per path.
	Inner []int
}

func (e *APIError) Error() string {
	inner := ""
	if len(e.Inner) > 0 {
		inner = fmt.Sprintf("; per-path codes %v", e.Inner)
	}

	if e.Meaning != "" {
		return fmt.Sprintf("%s.%s v%d failed: DSM error %d (%s)%s", e.API, e.Method, e.Version, e.Code, e.Meaning, inner)
	}

	return fmt.Sprintf("%s.%s v%d failed: DSM error %d%s", e.API, e.Method, e.Version, e.Code, inner)
}

// InnerCodes returns the per-path codes carried by err, or nil.
func InnerCodes(err error) []int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Inner
	}

	return nil
}

// HTTPError is a non-2xx HTTP response from DSM.
type HTTPError struct {
	API        string
	Method     string
	StatusCode int
	Redirect   bool
	// PlainHTTP marks a request a server refused with 400 over an http
	// endpoint, as a port that serves HTTPS does.
	PlainHTTP bool
}

func (e *HTTPError) Error() string {
	if e.PlainHTTP {
		return fmt.Sprintf("%s.%s failed: the server refused a plain HTTP request (HTTP %d); if the port in endpoint serves HTTPS, start endpoint with https://", e.API, e.Method, e.StatusCode)
	}

	if e.Redirect {
		return fmt.Sprintf("%s.%s failed: DSM answered with a redirect (HTTP %d), which the provider never follows; point endpoint at the address DSM serves the Web API on", e.API, e.Method, e.StatusCode)
	}

	return fmt.Sprintf("%s.%s failed: HTTP %d %s", e.API, e.Method, e.StatusCode, http.StatusText(e.StatusCode))
}

// CrashError is an HTML page where DSM should have sent JSON, which is what
// DSM returns when a Web API handler crashes.
type CrashError struct {
	API        string
	Method     string
	StatusCode int
}

func (e *CrashError) Error() string {
	return fmt.Sprintf("%s.%s failed: DSM returned an HTML page (HTTP %d) instead of JSON; the handler probably crashed, check Log Center", e.API, e.Method, e.StatusCode)
}

// TransportError is a failure below HTTP. Cause is a fixed category; the
// underlying error is deliberately not kept, because Go's *url.Error quotes the
// request URL.
type TransportError struct {
	API    string
	Method string
	Cause  TransportCause
	// Sent reports whether the whole request was written before the failure,
	// so DSM may have acted on it.
	Sent bool
}

func (e *TransportError) Error() string {
	hint := ""
	switch e.Cause {
	case CauseUnknownAuthority:
		hint = "; trust DSM's certificate with ca_file, or pin its public key with tls_spki_sha256"
	case CauseHostname:
		hint = "; use a name DSM's certificate holds in endpoint, or pin its public key with tls_spki_sha256"
	case CauseCertificate:
		hint = "; DSM's certificate is expired or otherwise not valid: replace it, or pin its public key with tls_spki_sha256"
	case CausePinMismatch:
		hint = "; DSM's certificate public key matches none of tls_spki_sha256, so DSM's certificate changed or the connection reached another server"
	case CauseNotTLS:
		hint = "; the port in endpoint does not serve HTTPS: use DSM's HTTPS port, or an http:// endpoint"
	case CauseDNS, CauseConnect:
		hint = "; check endpoint"
	default:
	}

	return fmt.Sprintf("%s.%s failed: cannot reach DSM (%s)%s", e.API, e.Method, e.Cause, hint)
}

// UnexpectedReplyError is a response that does not have the shape the
// provider expects.
type UnexpectedReplyError struct {
	API    string
	Method string
	What   string
}

func (e *UnexpectedReplyError) Error() string {
	return fmt.Sprintf("%s.%s failed: unexpected reply from DSM: %s", e.API, e.Method, e.What)
}

// UnsupportedAPIError means DSM does not offer a version of the API the
// provider can use.
type UnsupportedAPIError struct {
	API      string
	Method   string
	Want     []int
	Present  bool
	Min, Max int64
}

func (e *UnsupportedAPIError) Error() string {
	want := make([]string, len(e.Want))
	for i, v := range e.Want {
		want[i] = fmt.Sprint(v)
	}

	if !e.Present {
		return fmt.Sprintf("%s.%s: DSM does not offer %s; the provider needs version %s", e.API, e.Method, e.API, strings.Join(want, " or "))
	}

	return fmt.Sprintf("%s.%s: DSM offers %s versions %d-%d; the provider needs version %s", e.API, e.Method, e.API, e.Min, e.Max, strings.Join(want, " or "))
}

// FormatMismatchError means DSM advertises a request format other than the one
// the provider encodes for, so sending the request could store mangled values.
type FormatMismatchError struct {
	API    string
	Method string
	Want   Format
}

func (e *FormatMismatchError) Error() string {
	return fmt.Sprintf("%s.%s: DSM advertises another request format than the %s one the provider encodes; refusing to send", e.API, e.Method, e.Want)
}

// AuthError is a failed DSM sign-in. Once returned, the client fails every
// later call with the same error instead of trying again.
type AuthError struct {
	Username string
	Code     int
}

func (e *AuthError) Error() string {
	reason, ok := authErrorCodes[e.Code]
	if !ok {
		if common, found := commonErrorCodes[e.Code]; found {
			reason = common
		} else {
			reason = "unrecognised code"
		}
	}

	return fmt.Sprintf("DSM sign-in as %q failed: DSM error %d (%s)", e.Username, e.Code, reason)
}

// ConfigError is a client-side configuration problem found at call time.
type ConfigError struct {
	What string
}

func (e *ConfigError) Error() string {
	return e.What
}

// RequestError is a request the client refused to build.
type RequestError struct {
	API    string
	Method string
	What   string
}

func (e *RequestError) Error() string {
	return fmt.Sprintf("%s.%s: %s", e.API, e.Method, e.What)
}

// NotSentError is a failure before a request was sent: resolving the API or
// signing in failed, so DSM never saw the request itself.
type NotSentError struct {
	API    string
	Method string
	Err    error
}

func (e *NotSentError) Error() string { return e.Err.Error() }

func (e *NotSentError) Unwrap() error { return e.Err }

// SessionLostError latches a client after DSM dropped its session too often
// in a row.
type SessionLostError struct {
	Drops int
}

func (e *SessionLostError) Error() string {
	return fmt.Sprintf("DSM ended the provider's session %d times in a row; the provider stops signing in again for this run", e.Drops)
}

// ErrorCode returns the DSM error code of the API call err reports, or 0. A
// rejected sign-in is an AuthError and has no code here, but the code DSM gave
// any other request made for the call, such as a busy sign-in, shows through.
func ErrorCode(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}

	return 0
}

// OutcomeUnknown reports whether a failed write may still have taken effect,
// so the caller must read DSM before deciding anything, and never send the
// write again. Every other error is a refusal: DSM, or the client before
// sending, declined the request.
func OutcomeUnknown(err error) bool {
	var (
		notSent       *NotSentError
		transportErr  *TransportError
		crashErr      *CrashError
		unexpectedErr *UnexpectedReplyError
		httpErr       *HTTPError
		apiErr        *APIError
	)

	switch {
	case errors.As(err, &notSent):
		return false
	case errors.As(err, &transportErr):
		return transportErr.Sent
	case errors.As(err, &crashErr), errors.As(err, &unexpectedErr):
		return true
	case errors.As(err, &httpErr):
		return !httpErr.Redirect && httpErr.StatusCode >= 500
	case errors.As(err, &apiErr):
		return isUnsettledCode(apiErr.Code)
	}

	return false
}

// SafeError is implemented by errors outside this package whose message is
// built from fixed text and the names of objects: never a secret, a URL or a
// response body.
type SafeError interface {
	error
	SafeError()
}

// Transient reports whether a failed read may succeed if sent again soon: the
// network or DSM was briefly unavailable or busy. No refusal is transient. A
// failure before sending (fetching the API list, signing in) counts as its
// cause does. That includes the password confirmation a write needs, so ask
// this only about a read: OutcomeUnknown is the question for a write.
func Transient(err error) bool {
	var (
		notSent      *NotSentError
		transportErr *TransportError
		crashErr     *CrashError
		httpErr      *HTTPError
		apiErr       *APIError
	)

	switch {
	case errors.As(err, &notSent):
		return Transient(notSent.Err)
	case errors.As(err, &transportErr):
		// A rejected certificate, a server that does not speak TLS, or a
		// cancelled call stays that way however often it is retried.
		switch transportErr.Cause {
		case CauseHostname, CauseUnknownAuthority, CauseCertificate, CausePinMismatch, CauseNotTLS, CauseCanceled:
			return false
		default:
			return true
		}
	case errors.As(err, &crashErr):
		return true
	case errors.As(err, &httpErr):
		return !httpErr.Redirect && httpErr.StatusCode >= 500
	case errors.As(err, &apiErr):
		return isUnsettledCode(apiErr.Code)
	}

	return false
}

// IsSafe reports whether err's message can be shown as it is: one of this
// package's error types, or a SafeError. Only the error itself counts, and a
// NotSentError's cause: a foreign error that wraps a safe one may add text of
// its own.
func IsSafe(err error) bool {
	switch e := err.(type) { //nolint:errorlint // Deliberately not unwrapped: a wrapper may add unsafe text (see above).
	case *NotSentError:
		return IsSafe(e.Err)
	case *APIError, *HTTPError, *CrashError, *TransportError, *UnexpectedReplyError, *UnsupportedAPIError,
		*FormatMismatchError, *AuthError, *ConfigError, *RequestError, *SessionLostError, SafeError:
		return true
	}

	return false
}
