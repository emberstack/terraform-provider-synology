package filestation_test

import (
	"crypto/md5" //nolint:gosec // compared with the provider's digest
	"encoding/hex"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func pathConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\ndata \"synology_filestation_path\" \"test\" {\n"+body+"\n}\n")
}

func TestFileStationPathDataSource(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	content := []byte("hello\n")
	f.AddFile("/tfacc-s/app/sub/a.txt", content)
	f.AddFile("/tfacc-s/app/b.bin", []byte{1, 2, 3})
	f.AddFile("/tfacc-s/img/seed.iso", []byte("iso"))
	f.AddFolder("/tfacc-s/mnt")
	f.MountISO("/tfacc-s/img/seed.iso", "/tfacc-s/mnt")

	sum := md5.Sum(content) //nolint:gosec // see the import
	ds := "data.synology_filestation_path.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: pathConfig(f, `
  path           = "/tfacc-s/app/sub/a.txt"
  compute_md5    = true
  check_writable = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "exists", "true"),
					resource.TestCheckResourceAttr(ds, "is_dir", "false"),
					resource.TestCheckResourceAttr(ds, "size", "6"),
					resource.TestCheckResourceAttr(ds, "md5", hex.EncodeToString(sum[:])),
					resource.TestCheckResourceAttr(ds, "real_path", "/volume1/tfacc-s/app/sub/a.txt"),
					resource.TestCheckResourceAttr(ds, "owner", f.Username),
					resource.TestCheckResourceAttr(ds, "posix_mode", "777"),
					resource.TestCheckResourceAttr(ds, "mount_point_type", ""),
					resource.TestCheckResourceAttr(ds, "writable", "true"),
					resource.TestMatchResourceAttr(ds, "created_time", regexp.MustCompile(`^20\d\d-\d\d-\d\dT\d\d:\d\d:\d\dZ$`)),
					resource.TestCheckNoResourceAttr(ds, "folder_size"),
				),
			},
			{
				Config: pathConfig(f, `
  path                = "/tfacc-s/app"
  compute_folder_size = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "is_dir", "true"),
					resource.TestCheckNoResourceAttr(ds, "size"),
					resource.TestCheckResourceAttr(ds, "folder_size", "9"),
					resource.TestCheckResourceAttr(ds, "file_count", "2"),
					resource.TestCheckResourceAttr(ds, "folder_count", "1"),
					resource.TestCheckNoResourceAttr(ds, "writable"),
					resource.TestCheckNoResourceAttr(ds, "md5"),
				),
			},
			{
				// A file counts as itself.
				Config: pathConfig(f, `
  path                = "/tfacc-s/app/sub/a.txt"
  compute_folder_size = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "is_dir", "false"),
					resource.TestCheckResourceAttr(ds, "folder_size", "6"),
					resource.TestCheckResourceAttr(ds, "file_count", "1"),
					resource.TestCheckResourceAttr(ds, "folder_count", "0"),
				),
			},
			{
				// A shared folder itself is allowed; an ISO mount is read-only.
				Config: pathConfig(f, `
  path           = "/tfacc-s/mnt"
  check_writable = true
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "mount_point_type", "iso"),
					resource.TestCheckResourceAttr(ds, "writable", "false"),
				),
			},
			{
				Config: pathConfig(f, `  path = "/tfacc-s"`),
				Check:  resource.TestCheckResourceAttr(ds, "is_dir", "true"),
			},
			{
				// A missing path, also under a missing shared folder, reads
				// as missing.
				Config: pathConfig(f, `  path = "/tfacc-gone/x"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(ds, "exists", "false"),
					resource.TestCheckNoResourceAttr(ds, "is_dir"),
					resource.TestCheckNoResourceAttr(ds, "real_path"),
				),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload") + f.Calls("SYNO.FileStation.CreateFolder.create"); n != 0 {
		t.Errorf("the data source wrote to DSM %d times", n)
	}
}

func TestFileStationPathDataSourceRefusals(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFile("/tfacc-s/a.txt", []byte("x"))

	for want, body := range map[string]string{
		`Invalid path`:           `  path = "tfacc-s/a.txt"`,
		`Invalid wait_timeout`:   "  path = \"/tfacc-s/a.txt\"\n  wait_timeout = \"soon\"",
		`compute_md5 applies to`: "  path = \"/tfacc-s\"\n  compute_md5 = true",
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: pathConfig(f, body), ExpectError: regexp.MustCompile(want)}},
			})
		})
	}
}

// wait_for_exists waits for a path to appear, and fails when it does not.
func TestFileStationPathDataSourceWait(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      pathConfig(f, "  path = \"/tfacc-s/late.txt\"\n  wait_for_exists = true\n  wait_timeout = \"3s\""),
				ExpectError: regexp.MustCompile(`(?s)Path did not appear.*within 3s`),
			},
			{
				PreConfig: func() {
					go func() {
						time.Sleep(time.Second)
						f.AddFile("/tfacc-s/late.txt", []byte("x"))
					}()
				},
				Config: pathConfig(f, "  path = \"/tfacc-s/late.txt\"\n  wait_for_exists = true\n  wait_timeout = \"30s\""),
				Check:  resource.TestCheckResourceAttr("data.synology_filestation_path.test", "exists", "true"),
			},
		},
	})
}

// An MD5 task DSM drops before reporting it is started once more.
func TestFileStationPathDataSourceMD5Restart(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFile("/tfacc-s/a.txt", []byte("x"))
	f.FailOnce("SYNO.FileStation.MD5.status", 599)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: pathConfig(f, "  path = \"/tfacc-s/a.txt\"\n  compute_md5 = true"),
			Check:  resource.TestCheckResourceAttr("data.synology_filestation_path.test", "md5", md5Of([]byte("x"))),
		}},
	})

	// Terraform reads the data source more than once; the first read
	// started a second task after the dropped one, and failed without it.
	if starts, polls := f.Calls("SYNO.FileStation.MD5.start"), f.Calls("SYNO.FileStation.MD5.status"); starts < 2 || polls != starts {
		t.Errorf("%d MD5 tasks started and %d polled; want one restart", starts, polls)
	}
}
