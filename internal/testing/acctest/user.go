package acctest

import (
	"crypto/rand"
	"encoding/hex"
	"testing"
)

// Password returns a random password for a throwaway user, with upper and
// lower case, digits and a symbol. A run that is killed leaves the user in DSM
// until the next sweep, so its password must not follow from its name. Tests
// never log it.
func Password(t *testing.T) string {
	t.Helper()

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return "Tf#9" + hex.EncodeToString(b)
}
