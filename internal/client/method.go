package client

import "time"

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
	// SessionCodes are codes DSM answers a read of this method now and then
	// for a session it otherwise serves, such as Surveillance Station's 105
	// on its camera APIs. A read answered one is sent once more in a fresh
	// session, as after a lost session, but the old session does not count as
	// lost: an account that lacks the permission still gets the code.
	SessionCodes []int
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
	// Settings marks a write to a setting DSM keeps once rather than to a named
	// object. The write guard admits it only when settings writes are allowed,
	// and still runs its checks.
	Settings bool
	// Timeout is how long one attempt of this method may take, for methods
	// DSM answers only when long work is done, such as a container build. The
	// provider's timeout applies instead when it is longer, and the caller's
	// context bounds both.
	Timeout time.Duration
	// KeyedShapes names objects in the reply's data whose keys are ids or
	// names rather than fields, as dot paths from data ("" is data itself;
	// arrays are passed through). The reply-shape recorder records each as
	// one key, "*", holding the merge of its values, so recordings compare
	// across runs and never keep the ids.
	KeyedShapes []string
	// KeyedParams marks a method whose parameter names are ids or names
	// rather than fields, such as one filter per event type. The reply-shape
	// recorder records them as one name, "*", for the same reason.
	KeyedParams bool
}
