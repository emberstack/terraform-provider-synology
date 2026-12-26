package filestation_test

import (
	"crypto/md5" //nolint:gosec // compared with the provider's digest
	"encoding/hex"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/iso"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func md5Of(b []byte) string {
	sum := md5.Sum(b) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

func holdsImage(f *dsmfake.Fake, p string, want []byte) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, ok := f.FileContent(p)
		if !ok {
			return fmt.Errorf("no file at %s", p)
		}

		if md5Of(got) != md5Of(want) {
			return fmt.Errorf("%s holds another image", p)
		}

		return nil
	}
}

func isoConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_iso\" \"test\" {\n"+body+"\n}\n")
}

func TestFileStationISO(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	want, err := iso.Build("DATA_1", []iso.File{{Path: "a/b.txt", Data: []byte("text")}, {Path: "bin", Data: []byte{0, 0xff}}})
	if err != nil {
		t.Fatal(err)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: isoConfig(f, `
  path         = "/tfacc-s/data.iso"
  volume_label = "DATA_1"
  files        = { "a/b.txt" = "text" }
  files_base64 = { "bin" = "AP8=" }
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					holdsImage(f, "/tfacc-s/data.iso", want),
					resource.TestCheckResourceAttr("synology_filestation_iso.test", "md5", md5Of(want)),
				),
			},
			{
				Config: isoConfig(f, `
  path         = "/tfacc-s/data.iso"
  volume_label = "DATA_1"
  files        = { "a/b.txt" = "text" }
  files_base64 = { "bin" = "AP8=" }
`),
				PlanOnly: true,
			},
		},
	})
}

// isoBody is an image resource's body with files' value as given.
func isoBody(files string) string {
	return "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"l\"\n  files = " + files
}

func TestFileStationImageValidation(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	for _, tc := range []struct{ name, config, want string }{
		{"volume label", isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"has space\""), `Invalid volume label`},
		{"absolute path in the image", isoConfig(f, isoBody(`{ "/abs" = "x" }`)), `Invalid image path`},
		{"file below a file", isoConfig(f, isoBody(`{ "a" = "x", "a/b" = "y" }`)), `(?s)Invalid image path.*Path\s+"a/b"\s+lies\s+below\s+"a"`},
		{
			"file below a file of the other map", isoConfig(f, isoBody(`{ "a" = "x" }`)+"\n  files_base64 = { \"a/b/c\" = \"eA==\" }"),
			`(?s)Invalid image path.*Path\s+"a/b/c"\s+lies\s+below\s+"a"`,
		},
		{"file in both maps", isoConfig(f, isoBody(`{ "a" = "x" }`)+"\n  files_base64 = { \"a\" = \"eA==\" }"), `Path given twice`},
		{"base64", isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"l\"\n  files_base64 = { \"a\" = \"!!\" }"), `Invalid base64`},
		// Errors of the files show together with those of another attribute.
		{"path and files", isoConfig(f, "  path = \"/tfacc-s\"\n  volume_label = \"l\"\n  files = { \"/abs\" = \"x\" }"), `Invalid image path`},
		{"image over the limit", isoConfig(f, isoBody(`{ "a" = format("%16777217s", "") }`)), `Image too large`},
		{"both user data", cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data = \"x\"\n  user_data_wo = \"y\"\n  user_data_wo_version = 1"), `Conflicting user data`},
		{"no user data", cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\""), `Missing user data`},
		{"write-only user data without version", cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data_wo = \"y\""), `Missing user_data_wo_version`},
		{
			"version without write-only user data", cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data = \"y\"\n  user_data_wo_version = 1"),
			`user_data_wo_version without user_data_wo`,
		},
		{
			"write-only image over the limit", cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data_wo = format(\"%16777217s\", \"\")\n  user_data_wo_version = 1"),
			`Image too large`,
		},
		{"path", cloudInitConfig(f, "  path = \"/tfacc-s\"\n  user_data = \"x\""), `Invalid path`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: tc.config, PlanOnly: true, ExpectError: regexp.MustCompile(tc.want)}},
			})
		})
	}
}

// Another file at the image's path is a change like any other, however large:
// its digest is DSM's own, and the next apply uploads the image again.
func TestFileStationImageReplacedByALargeFile(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := isoConfig(f, isoBody(`{ "a.txt" = "x" }`))

	want, err := iso.Build("l", []iso.File{{Path: "a.txt", Data: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { f.AddFile("/tfacc-s/a.iso", make([]byte, client.MaxTransferBytes+1)) },
				Config:    config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_filestation_iso.test", plancheck.ResourceActionUpdate),
				}},
				Check: holdsImage(f, "/tfacc-s/a.iso", want),
			},
		},
	})
}

func TestFileStationFolderWhereTheImageWas(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := isoConfig(f, isoBody(`{ "a.txt" = "x" }`))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.RemovePath("/tfacc-s/a.iso")
					f.AddFolder("/tfacc-s/a.iso")
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`A folder is where the image was`),
			},
			// The folder removed, the image is made again.
			{PreConfig: func() { f.RemovePath("/tfacc-s/a.iso") }, Config: config},
		},
	})
}

// An update planned without a refresh that sends no image (create_parents
// alone changed) still reads the image: one that is gone is an error, and one
// whose shared folder is unavailable is not taken for gone.
func TestFileStationImageMissingWithoutRefresh(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// away takes the image away and returns what brings its place back.
		away func(*dsmfake.Fake) func()
		want string
	}{
		{"image", func(f *dsmfake.Fake) func() {
			f.RemovePath("/tfacc-s/a.iso")
			return func() {}
		}, `Image is missing on DSM`},
		{"shared folder", func(f *dsmfake.Fake) func() {
			saved := f.RemoveShare("tfacc-s")
			return func() { f.AddShare(saved) }
		}, `(?s)Shared folder is unavailable.*cannot\s+be\s+updated`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			body := isoBody(`{ "a.txt" = "x" }`)

			var back func()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: isoConfig(f, body)},
					{
						PreConfig:   func() { back = tc.away(f) },
						Config:      isoConfig(f, body+"\n  create_parents = true"),
						ExpectError: regexp.MustCompile(tc.want),
					},
					{
						PreConfig: func() { back() },
						Config:    acctest.FakeConfig(f, ""),
						Check:     pathGone(f, "/tfacc-s/a.iso"),
					},
				},
			})
		})
	}
}
