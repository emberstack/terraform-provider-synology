package filestation_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Under the acceptance write guard, an edit or delete of a sharing link the
// guard did not see on a tfacc- path is refused. The refusal is a safe error,
// shown verbatim in a diagnostic, so it must not quote the link's id: the id
// is the bearer secret of the link's URL.
func TestSharingGuardRefusalOmitsTheLinkID(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)

	const secret = "AbCdEfGhSecret"

	for _, err := range []error{
		filestation.EditLink(context.Background(), c, secret, filestation.LinkSettings{Protect: filestation.ProtectNone}, client.Secret{}),
		filestation.DeleteLink(context.Background(), c, secret),
	} {
		switch {
		case err == nil:
			t.Fatal("the guard let the write through")
		case strings.Contains(err.Error(), secret):
			t.Errorf("the refusal quotes the link id: %s", strings.ReplaceAll(err.Error(), secret, "<LINK-ID>"))
		}
	}
}
