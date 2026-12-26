package filestation_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func fileConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_file\" \"test\" {\n"+body+"\n}\n")
}

func fileContentIs(f *dsmfake.Fake, p, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, ok := f.FileContent(p)
		if !ok {
			return fmt.Errorf("no file at %s", p)
		}

		if string(got) != want {
			return fmt.Errorf("%s holds %q, want %q", p, got, want)
		}

		return nil
	}
}

func TestFileStationFileLifecycle(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	p := "/tfacc-s/app.conf"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, p),
		Steps: []resource.TestStep{
			{
				Config: fileConfig(f, `
  path    = "/tfacc-s/app.conf"
  content = "line one\r\nline two\n"
`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_file.test", "id", p),
					resource.TestCheckResourceAttr("synology_filestation_file.test", "real_path", "/volume1"+p),
					resource.TestCheckResourceAttr("synology_filestation_file.test", "content", "line one\r\nline two\n"),
					fileContentIs(f, p, "line one\r\nline two\n"),
				),
			},
			{
				// An edit outside Terraform shows as a diff ...
				PreConfig: func() { f.EditFile(p, []byte("edited in DSM")) },
				Config: fileConfig(f, `
  path    = "/tfacc-s/app.conf"
  content = "line one\r\nline two\n"
`),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				// ... and the next apply puts the configured content back.
				Config: fileConfig(f, `
  path    = "/tfacc-s/app.conf"
  content = "line one\r\nline two\n"
`),
				Check: fileContentIs(f, p, "line one\r\nline two\n"),
			},
			{
				Config: fileConfig(f, `
  path    = "/tfacc-s/app.conf"
  content = "version two"
`),
				Check: fileContentIs(f, p, "version two"),
			},
			{
				ResourceName:      "synology_filestation_file.test",
				ImportState:       true,
				ImportStateId:     p,
				ImportStateVerify: true,
			},
			{
				Config: fileConfig(f, `
  path    = "/tfacc-s/app.conf"
  content = "version two"
`),
				ResourceName:    "synology_filestation_file.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

// content_wo never reaches plan or state; it is sent when its version
// changes, and an edit outside Terraform is not detected.
func TestFileStationFileWriteOnlyContent(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	p := "/tfacc-s/secret.env"

	config := func(content string, version int) string {
		return fileConfig(f, fmt.Sprintf(`
  path               = %q
  content_wo         = %q
  content_wo_version = %d
`, p, content, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, p),
		Steps: []resource.TestStep{
			{
				Config: config("TOKEN=one", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileContentIs(f, p, "TOKEN=one"),
					resource.TestCheckNoResourceAttr("synology_filestation_file.test", "content"),
					resource.TestCheckNoResourceAttr("synology_filestation_file.test", "content_wo"),
					resource.TestCheckResourceAttr("synology_filestation_file.test", "content_wo_version", "1"),
				),
			},
			{
				Config:   config("TOKEN=two", 1),
				PlanOnly: true,
			},
			{
				Config: config("TOKEN=two", 2),
				Check:  fileContentIs(f, p, "TOKEN=two"),
			},
			{
				PreConfig: func() { f.EditFile(p, []byte("edited in DSM")) },
				Config:    config("TOKEN=two", 2),
				PlanOnly:  true,
			},
		},
	})
}

func TestFileStationFileCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFile("/tfacc-s/app.conf", []byte("theirs"))
	f.AddFolder("/tfacc-s/dir")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n  content = \"ours\""),
				ExpectError: regexp.MustCompile(`already has a file`),
			},
			{
				Config:      fileConfig(f, "  path = \"/tfacc-s/dir\"\n  content = \"ours\""),
				ExpectError: regexp.MustCompile(`already has a folder`),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 0 {
		t.Fatalf("%d uploads were sent", n)
	}

	if got, _ := f.FileContent("/tfacc-s/app.conf"); string(got) != "theirs" {
		t.Fatalf("the existing file was changed to %q", got)
	}
}

func TestFileStationFileParentMustExistUnlessAsked(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      fileConfig(f, "  path = \"/tfacc-s/a/b.txt\"\n  content = \"x\""),
				ExpectError: regexp.MustCompile(`(?s)Parent folder is missing.*/tfacc-s/a does not exist`),
			},
			{
				Config: fileConfig(f, "  path = \"/tfacc-s/a/b.txt\"\n  content = \"x\"\n  create_parents = true"),
				Check:  fileContentIs(f, "/tfacc-s/a/b.txt", "x"),
			},
		},
	})
}

// A reply lost after DSM stored the file is reconciled by reading it back,
// never by uploading again.
func TestFileStationFileLostUploadReplyIsReadBack(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.FailAfterOnce("SYNO.FileStation.Upload.upload", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n  content = \"x\""),
			Check:  fileContentIs(f, "/tfacc-s/app.conf", "x"),
		}},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 1 {
		t.Fatalf("%d uploads were sent, want 1", n)
	}
}

func TestFileStationFileRefusedUploadLeavesNothing(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.FailOnce("SYNO.FileStation.Upload.upload", 105)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n  content = \"x\""),
			ExpectError: regexp.MustCompile(`Creating DSM file`),
		}},
	})

	if f.PathExists("/tfacc-s/app.conf") {
		t.Fatal("a file exists after a refused upload")
	}
}

func TestFileStationFileValidation(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	// One byte over the limit: a string padded to that width.
	tooLarge := fmt.Sprintf(`format("%%%ds", "")`, client.MaxTransferBytes+1)

	cases := map[string]string{
		`Conflicting content`:               "  path = \"/tfacc-s/a\"\n  content = \"x\"\n  content_wo = \"y\"\n  content_wo_version = 1",
		`Missing content`:                   "  path = \"/tfacc-s/a\"",
		`Missing content_wo_version`:        "  path = \"/tfacc-s/a\"\n  content_wo = \"y\"",
		`content_wo_version without`:        "  path = \"/tfacc-s/a\"\n  content = \"x\"\n  content_wo_version = 1",
		`Invalid path`:                      "  path = \"/tfacc-s\"\n  content = \"x\"",
		`Invalid path.*absolute, clean`:     "  path = \"tfacc-s/a\"\n  content = \"x\"",
		`Invalid path.*must be an absolute`: "  path = \"/tfacc-s/./a\"\n  content = \"x\"",
		`Invalid path.*backslash`:           "  path = \"/tfacc-s/a\\\\b\"\n  content = \"x\"",
		`Invalid path.*trailing slash`:      "  path = \"/tfacc-s/a/\"\n  content = \"x\"",
		`Invalid path.*not\s+the\s+shared`:  "  path = \"/tfacc-s\"\n  content_wo = \"y\"\n  content_wo_version = 1",
		`Invalid base64`:                    "  path = \"/tfacc-s/a\"\n  content_base64 = \"not base64\"",
		`File too large.*content = `:        "  path = \"/tfacc-s/a\"\n  content = " + tooLarge,
		`File too large.*content_base64 = `: "  path = \"/tfacc-s/a\"\n  content_base64 = base64encode(" + tooLarge + ")",
	}

	for want, body := range cases {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					PlanOnly:    true,
					Config:      fileConfig(f, body),
					ExpectError: regexp.MustCompile(`(?s)` + want),
				}},
			})
		})
	}
}

// A form of the content that is unknown while planning may still turn out
// null, so it conflicts with nothing and makes nothing missing until it is
// known.
func TestFileStationFileUnknownContent(t *testing.T) {
	t.Parallel()

	const source = "\nresource \"terraform_data\" \"text\" {\n  input = \"x\"\n}\n"

	absent := "terraform_data.text.output == \"y\" ? \"never\" : null"

	for name, tc := range map[string]struct {
		body string
		err  *regexp.Regexp
	}{
		"plain content, the other absent": {body: "  content = \"x\"\n  content_base64 = " + absent},
		"write-only content, the other absent": {
			body: "  content = " + absent + "\n  content_wo = \"x\"\n  content_wo_version = 1",
		},
		"write-only content with its version, all unknown": {
			body: "  content_wo = terraform_data.text.output\n  content_wo_version = length(terraform_data.text.output)",
		},
		"known at apply, and two of them": {
			body: "  content = \"x\"\n  content_base64 = base64encode(terraform_data.text.output)",
			err:  regexp.MustCompile(`Conflicting content`),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			step := resource.TestStep{Config: fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n"+tc.body) + source, ExpectError: tc.err}

			if tc.err == nil {
				step.Check = fileContentIs(f, "/tfacc-s/app.conf", "x")
			}

			resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: acctest.FakeFactories(f), Steps: []resource.TestStep{step}})

			if tc.err != nil && f.PathExists("/tfacc-s/app.conf") {
				t.Error("the file was written")
			}
		})
	}
}

// While its shared folder is unavailable, a file stays in state and plans
// change nothing; once the shared folder is back, it reads as before.
func TestFileStationFileHeldWhileShareIsUnavailable(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n  content = \"x\"")

	var saved map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() { saved = f.RemoveShare("tfacc-s") },
				Config:    config,
				PlanOnly:  true,
			},
			{
				PreConfig: func() { f.AddShare(saved) },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 1 {
		t.Fatalf("%d uploads were sent, want 1", n)
	}
}

// A file deleted while its shared folder is there leaves state, so the next
// apply creates it again.
func TestFileStationFileMissingIsCreatedAgain(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := fileConfig(f, "  path = \"/tfacc-s/app.conf\"\n  content = \"x\"")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.RemovePath("/tfacc-s/app.conf") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: fileContentIs(f, "/tfacc-s/app.conf", "x")},
		},
	})
}

func TestFileStationFileImportOfMissingPathFails(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	for _, p := range []string{"/tfacc-s/nope.txt", "/tfacc-gone/nope.txt"} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:        fileConfig(f, fmt.Sprintf("  path = %q\n  content = \"x\"", p)),
					ResourceName:  "synology_filestation_file.test",
					ImportState:   true,
					ImportStateId: p,
					ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
				}},
			})
		})
	}
}

// An upload DSM refused saves nothing, even when a file is at the path
// afterwards: it belongs to someone else, and the destroy leaves it alone.
func TestFileStationFileCreateRefusalSavesNothing(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.FailAfterOnce("SYNO.FileStation.Upload.upload", 105) },
			Config:      fileConfig(f, "  path = \"/tfacc-s/refused.txt\"\n  content = \"x\""),
			ExpectError: regexp.MustCompile(`Creating DSM file`),
		}},
	})

	if !f.PathExists("/tfacc-s/refused.txt") || f.Calls("SYNO.FileStation.Delete.delete") != 0 {
		t.Fatal("the file was taken into state and deleted by the destroy")
	}
}

// A destroy while the shared folder is unavailable fails instead of forgetting
// the file; once the shared folder is back, the destroy deletes it.
func TestFileStationFileDeleteWaitsForItsShare(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")

	var saved map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/a.txt"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { saved = f.RemoveShare("tfacc-s") },
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Shared folder is unavailable`),
			},
			{
				PreConfig: func() { f.AddShare(saved) },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})
}

// Binary content goes through content_base64 byte for byte, with its digest
// known at plan time; an import of a file that is not UTF-8 lands there.
func TestFileStationFileBinary(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	p := "/tfacc-s/blob.bin"
	data := []byte{0xff, 0xfe, 0x00, 0x01, 0x80}
	b64 := base64.StdEncoding.EncodeToString(data)
	name := "synology_filestation_file.test"

	config := fileConfig(f, fmt.Sprintf("  path = %q\n  content_base64 = %q", p, b64))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					fileContentIs(f, p, string(data)),
					resource.TestCheckResourceAttr(name, "md5", md5Of(data)),
					resource.TestCheckResourceAttr(name, "size", "5"),
					resource.TestCheckNoResourceAttr(name, "content"),
					resource.TestCheckResourceAttrSet(name, "created_time"),
				),
			},
			{Config: config, PlanOnly: true},
			{
				PreConfig:          func() { f.AddFile(p, []byte{0xff}) },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: fileContentIs(f, p, string(data))},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateId:     p,
				ImportStateVerify: true,
			},
		},
	})
}

// A file above 1 MiB is compared by DSM's MD5 digest, not downloaded.
func TestFileStationFileLargeComparedByDigest(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.SetTaskPolls(1)

	p := "/tfacc-s/large.bin"
	data := make([]byte, 2<<20)

	for i := range data {
		data[i] = byte(i * 7)
	}

	config := fileConfig(f, fmt.Sprintf("  path = %q\n  content_base64 = %q", p, base64.StdEncoding.EncodeToString(data)))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config, Check: resource.TestCheckResourceAttr("synology_filestation_file.test", "md5", md5Of(data))},
			{Config: config, PlanOnly: true},
			{
				PreConfig: func() {
					changed := append([]byte(nil), data...)
					changed[100] ^= 1
					f.EditFile(p, changed)
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Download.download"); n != 1 {
		t.Errorf("%d downloads, want 1: the changed file, after its digest differed", n)
	}

	if f.Calls("SYNO.FileStation.MD5.start") == 0 {
		t.Error("no MD5 task was started")
	}
}

// Write-only base64 content: no digest in state, sent when its version
// changes; the same bytes moved between forms upload nothing.
func TestFileStationFileWriteOnlyBase64(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	p := "/tfacc-s/key.bin"
	name := "synology_filestation_file.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: fileConfig(f, fmt.Sprintf("  path = %q\n  content_base64_wo = \"AAEC\"\n  content_wo_version = 1", p)),
				Check: resource.ComposeAggregateTestCheckFunc(
					fileContentIs(f, p, "\x00\x01\x02"),
					resource.TestCheckNoResourceAttr(name, "md5"),
					resource.TestCheckResourceAttr(name, "size", "3"),
				),
			},
			{
				Config: fileConfig(f, fmt.Sprintf("  path = %q\n  content_base64 = \"AAEC\"", p)),
				Check:  resource.TestCheckResourceAttr(name, "md5", md5Of([]byte{0, 1, 2})),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 1 {
		t.Errorf("%d uploads, want 1", n)
	}
}

// A refused upload of new write-only content keeps the prior
// content_wo_version, so the next apply sends it again.
func TestFileStationFileWriteOnlyVersionKeptAfterRefusedUpload(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	name := "synology_filestation_file.test"

	config := func(content string, v int) string {
		return fileConfig(f, fmt.Sprintf("  path = \"/tfacc-s/s.env\"\n  content_wo = %q\n  content_wo_version = %d", content, v))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config("one", 1)},
			{PreConfig: func() { f.FailOnce("SYNO.FileStation.Upload.upload", 407) }, Config: config("two", 2), ExpectError: regexp.MustCompile(`Updating DSM file`)},
			{Config: config("two", 2), PlanOnly: true, ExpectNonEmptyPlan: true},
			{Config: config("two", 2), Check: resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(name, "content_wo_version", "2"), fileContentIs(f, "/tfacc-s/s.env", "two"))},
		},
	})
}

// Files of exactly 1 MiB (compared by download) and 1 MiB + 1 (by DSM's MD5)
// both show a same-size edit made outside Terraform.
func TestFileStationFileDigestBoundary(t *testing.T) {
	t.Parallel()

	for _, n := range []int{1 << 20, 1<<20 + 1} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			body := bytes.Repeat([]byte("a"), n)
			config := fileConfig(f, fmt.Sprintf("  path = \"/tfacc-s/big.txt\"\n  content_base64 = %q", base64.StdEncoding.EncodeToString(body)))

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							changed := append([]byte(nil), body...)
							changed[n/2] = 'b'
							f.EditFile("/tfacc-s/big.txt", changed)
						},
						Config: config, PlanOnly: true, ExpectNonEmptyPlan: true,
					},
				},
			})
		})
	}
}

// A file that another file replaced at its path after state last read it is
// not deleted: a plan without refresh (terraform apply -refresh=false, as
// with a tainted object's replacement on another NAS) carries stale state.
func TestFileStationFileDeleteRefusesAnotherFile(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: fileConfig(f, `  path = "/tfacc-s/app.env"
  content = "ours"`)},
			{
				PreConfig: func() {
					f.RemovePath("/tfacc-s/app.env")
					f.AddFile("/tfacc-s/app.env", []byte("theirs"))
				},
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`Another file is at the path`),
			},
			{
				// The other file is untouched. A refresh reads what is there
				// now; the destroy after it deletes it.
				PreConfig: func() {
					if got, _ := f.FileContent("/tfacc-s/app.env"); string(got) != "theirs" {
						t.Errorf("the other file holds %q", got)
					}
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// A file and an image changed in DSM after the last refresh, then changed by
// a plan made without a refresh in what DSM decides nothing about (a file's
// create_parents, an image's name): the apply returns the size and times it
// planned, and the next refresh shows the change.
func TestFileStationChangedOutsideThenUpdatedWithoutRefresh(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, before, after, path string }{
		{"file", "resource \"synology_filestation_file\" \"test\" {\n  path    = \"/tfacc-s/a.txt\"\n  content = \"x\"\n}\n",
			"resource \"synology_filestation_file\" \"test\" {\n  path           = \"/tfacc-s/a.txt\"\n  content        = \"x\"\n  create_parents = true\n}\n", "/tfacc-s/a.txt"},
		{"image", "resource \"synology_filestation_iso\" \"test\" {\n  path         = \"/tfacc-s/a.iso\"\n  volume_label = \"data\"\n  files        = { \"a.txt\" = \"x\" }\n}\n",
			"resource \"synology_filestation_iso\" \"test\" {\n  path         = \"/tfacc-s/b.iso\"\n  volume_label = \"data\"\n  files        = { \"a.txt\" = \"x\" }\n}\n", "/tfacc-s/a.iso"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: acctest.FakeConfig(f, tc.before)},
					{
						PreConfig: func() { f.EditFile(tc.path, []byte("changed in DSM")) },
						Config:    acctest.FakeConfig(f, tc.after),
					},
					{RefreshState: true, ExpectNonEmptyPlan: true},
				},
			})
		})
	}
}

// A file that grew over the limit outside Terraform is an error on refresh:
// its content does not fit in state.
func TestFileStationFileGrownOverTheLimit(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { f.EditFile("/tfacc-s/a.txt", make([]byte, client.MaxTransferBytes+1)) },
				Config:      config,
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`File too large`),
			},
			{
				PreConfig: func() { f.EditFile("/tfacc-s/a.txt", []byte("x")) },
				Config:    config,
				PlanOnly:  true,
			},
		},
	})
}

// An update of a file that DSM no longer has fails, whether or not it has
// content to send, and does not upload the file again; while its shared folder
// is unavailable, the error says that instead.
func TestFileStationFileUpdateNeedsTheFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, changed string }{
		{"content unchanged", "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"\n  create_parents = true"},
		{"content changed", "  path = \"/tfacc-s/a.txt\"\n  content = \"y\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)

			var saved map[string]any

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
				Steps: []resource.TestStep{
					{Config: fileConfig(f, "  path = \"/tfacc-s/a.txt\"\n  content = \"x\"")},
					{
						PreConfig:   func() { saved = f.RemoveShare("tfacc-s") },
						Config:      fileConfig(f, tc.changed),
						ExpectError: regexp.MustCompile(`(?s)Shared folder is unavailable.*cannot\s+be\s+updated`),
					},
					{
						PreConfig: func() {
							f.AddShare(saved)
							f.RemovePath("/tfacc-s/a.txt")
						},
						Config:      fileConfig(f, tc.changed),
						ExpectError: regexp.MustCompile(`File is missing on DSM`),
					},
					{RefreshState: true, ExpectNonEmptyPlan: true},
				},
			})

			if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 1 {
				t.Errorf("%d uploads were sent, want 1", n)
			}
		})
	}
}

// A folder that took a file's path is an error on refresh, and a destroy
// planned without one does not delete it.
func TestFileStationFileReplacedByAFolder(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		noRefresh bool
		err       string
	}{
		{"refresh", false, `A folder is where the file was`},
		{"destroy without a refresh", true, `(?s)A folder is where the file was.*so\s+it\s+is\s+not\s+deleted`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: tc.noRefresh}},
				Steps: []resource.TestStep{
					{Config: fileConfig(f, "  path = \"/tfacc-s/a\"\n  content = \"x\"")},
					{
						PreConfig: func() {
							f.RemovePath("/tfacc-s/a")
							f.AddFolder("/tfacc-s/a")
						},
						Config:      acctest.FakeConfig(f, ""),
						ExpectError: regexp.MustCompile(tc.err),
					},
					{
						PreConfig: func() {
							if !f.IsFolder("/tfacc-s/a") {
								t.Error("the folder was deleted")
							}

							f.RemovePath("/tfacc-s/a")
						},
						Config: acctest.FakeConfig(f, ""),
					},
				},
			})
		})
	}
}
