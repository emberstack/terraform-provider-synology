package configbackup_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/configbackup"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the configuration backup's state answers. It only reads.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	s, err := configbackup.Get(context.Background(), c)
	if err != nil || s.Enabled == nil || s.LastStatus == nil || s.EncryptionMethod == nil {
		t.Fatalf("get = %+v, %v", s, err)
	}
}

func TestConfigBackupContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Backup.Config.")
}

func TestAccConfigBackupContract(t *testing.T) {
	acctest.PreCheck(t)

	contract(t, acctest.Client(t))
}
