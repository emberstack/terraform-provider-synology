package fileservice_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Every SFTP write carries the port DSM has, as DSM's own page sends it, so
// a write never moves the SSH server's listener (the fake fails a write
// that would).
func TestSFTPWriteKeepsPort(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFileServiceSetting(apiSFTP, "portnum", 2222)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_fileservice_sftp", "  enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSFTP, "enable", true),
					holds(f, apiSFTP, "portnum", 2222),
					sent(f, apiSFTP+".set", "enable", "portnum"),
					resource.TestCheckResourceAttr("synology_fileservice_sftp.test", "port", "2222"),
				),
			},
			{
				Config: config(f, "synology_fileservice_sftp", "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSFTP, "portnum", 2222),
					sent(f, apiSFTP+".set", "enable", "portnum"),
				),
			},
		},
	})
}
