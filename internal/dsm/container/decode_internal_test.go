package container

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The provider decides from a network's containers and an image's tags, so a
// value of another shape is an error, never an empty list; null and a missing
// key are empty.
func TestDecodeListsStrictly(t *testing.T) {
	t.Parallel()

	decoders := map[string]func(dsm.Object) (int, error){
		`{"id": "n1", "name": "tfacc-net", "containers": %}`: func(o dsm.Object) (int, error) {
			n, err := decodeNetwork(o)
			return len(n.Containers), err
		},
		`{"id": "i1", "repository": "busybox", "tags": %}`: func(o dsm.Object) (int, error) {
			img, err := decodeImage(o)
			return len(img.Tags), err
		},
	}

	for item, decode := range decoders {
		for _, tc := range []struct {
			value string
			want  int
			fails bool
		}{
			{`["a", "b"]`, 2, false},
			{`[]`, 0, false},
			{`null`, 0, false},
			{`{"a": {}}`, 0, true},
			{`[{"name": "a"}]`, 0, true},
			{`"a"`, 0, true},
		} {
			raw := strings.Replace(item, "%", tc.value, 1)

			var o dsm.Object
			if err := json.Unmarshal([]byte(raw), &o); err != nil {
				t.Fatal(err)
			}

			n, err := decode(o)
			if n != tc.want || (err != nil) != tc.fails {
				t.Errorf("%s: %d items, %v; want %d, error %v", raw, n, err, tc.want, tc.fails)
			}
		}
	}
}
