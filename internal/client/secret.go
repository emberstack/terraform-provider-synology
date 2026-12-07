package client

import (
	"errors"
	"fmt"
	"io"
)

const redacted = "[redacted]"

// errSecretMarshal stops a Secret from being encoded as part of a larger
// value, where it would otherwise be sent as "[redacted]".
var errSecretMarshal = errors.New("a Secret is never marshalled; pass it as a parameter of its own")

// Secret holds a credential. Printing it yields "[redacted]", marshalling it
// fails, and only this package can read the value. The value sits behind a
// pointer, so printing a struct that holds a Secret in an unexported field
// shows an address, not the value.
type Secret struct {
	p *string
}

// NewSecret wraps v.
func NewSecret(v string) Secret {
	return Secret{p: &v}
}

// IsZero reports whether the secret is empty.
func (s Secret) IsZero() bool {
	return s.p == nil || *s.p == ""
}

func (s Secret) reveal() string {
	if s.p == nil {
		return ""
	}

	return *s.p
}

func (Secret) String() string { return redacted }

func (Secret) GoString() string { return redacted }

// Format covers every fmt verb, including %#v and %+v on structs that hold a
// Secret in an exported field.
func (Secret) Format(f fmt.State, _ rune) {
	_, _ = io.WriteString(f, redacted)
}

func (Secret) MarshalJSON() ([]byte, error) { return nil, errSecretMarshal }

func (Secret) MarshalText() ([]byte, error) { return nil, errSecretMarshal }
