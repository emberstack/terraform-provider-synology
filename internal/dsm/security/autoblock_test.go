package security_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A list that changes between its pages, so that an entry moves onto a page
// already read, is read once more from the start; one that changes again is
// an error that says so.
func TestEntriesWhileTheListChanges(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		churn int
		want  int
	}{{0, 600}, {1, 599}, {2, 0}} {
		t.Run(fmt.Sprint(tc.churn), func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			for i := range 600 {
				f.AddAutoBlockEntry("deny", fmt.Sprintf("198.51.%d.%d", 100+i/250, i%250))
			}

			c, _ := dsmtest.FakeClient(t, f)
			f.ChurnAutoBlockLists(tc.churn)

			got, err := security.Entries(context.Background(), c, "deny")

			switch {
			case tc.want == 0 && (err == nil || !strings.Contains(err.Error(), "changed while it was read")):
				t.Errorf("a list that kept changing read as %d entries, %v", len(got), err)
			case tc.want != 0 && (err != nil || len(got) != tc.want):
				t.Errorf("read %d entries, %v; want %d", len(got), err, tc.want)
			case tc.want != 0 && !slices.ContainsFunc(got, func(e security.Entry) bool { return e.Address == "198.51.102.0" }):
				// The 501st entry, which moved onto the first page.
				t.Errorf("the entry that moved between pages is missing")
			}
		})
	}
}
