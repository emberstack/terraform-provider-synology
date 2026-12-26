package nfsprivilege

import (
	"strings"
	"testing"
)

func TestClientProblem(t *testing.T) {
	t.Parallel()

	for client, ok := range map[string]bool{
		"*":                                   true,
		"192.0.2.0/24":                        true,
		"*.example.com":                       true,
		"@tfacc-group":                        true,
		"host[1-3].example.com":               true,
		"a~b+c{d}e:f^g!h$i<j>k&l`m\\n;o%p,q#": true,
		strings.Repeat("a", maxClient):        true,
		strings.Repeat("a", maxClient+1):      false,
		"":                                    false,
		"a b.example.com":                     false,
		"a\tb.example.com":                    false,
		"a=b.example.com":                     false,
		"a|b.example.com":                     false,
		"a'b.example.com":                     false,
		"a\"b.example.com":                    false,
		"a(b.example.com":                     false,
		"a)b.example.com":                     false,
	} {
		if why := clientProblem(client); (why == "") != ok {
			t.Errorf("clientProblem(%q) = %q", client, why)
		}
	}
}
