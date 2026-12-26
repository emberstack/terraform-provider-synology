package filestation_test

import (
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// fileStationFake is a fake DSM with one shared folder, tfacc-s.
func fileStationFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "tfacc-s", "vol_path": "/volume1", "desc": "", "uuid": "uuid-s",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}

	return f
}

func folderConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_folder\" \"test\" {\n"+body+"\n}\n")
}

func pathGone(f *dsmfake.Fake, p string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if f.PathExists(p) {
			return fmt.Errorf("%s still exists", p)
		}

		return nil
	}
}

func isFolder(f *dsmfake.Fake, p string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !f.IsFolder(p) {
			return fmt.Errorf("no folder at %s", p)
		}

		return nil
	}
}

func TestFileStationFolderLifecycle(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
		Steps: []resource.TestStep{
			{
				Config: folderConfig(f, `  path = "/tfacc-s/app"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.test", "id", "/tfacc-s/app"),
					resource.TestCheckResourceAttr("synology_filestation_folder.test", "real_path", "/volume1/tfacc-s/app"),
					resource.TestCheckResourceAttr("synology_filestation_folder.test", "deletion_protection", "true"),
					resource.TestCheckResourceAttr("synology_filestation_folder.test", "create_parents", "false"),
					isFolder(f, "/tfacc-s/app"),
				),
			},
			{
				ResourceName:      "synology_filestation_folder.test",
				ImportState:       true,
				ImportStateId:     "/tfacc-s/app",
				ImportStateVerify: true,
			},
			{
				// Imported folders are protected, so this imports without
				// changes.
				Config:          folderConfig(f, `  path = "/tfacc-s/app"`),
				ResourceName:    "synology_filestation_folder.test",
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: folderConfig(f, `
  path                = "/tfacc-s/app"
  deletion_protection = false
`),
				Check: resource.TestCheckResourceAttr("synology_filestation_folder.test", "deletion_protection", "false"),
			},
		},
	})
}

func TestFileStationFolderCreateNeverAdopts(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/app")
	f.AddFile("/tfacc-s/notes.txt", []byte("x"))

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      folderConfig(f, `  path = "/tfacc-s/app"`),
				ExpectError: regexp.MustCompile(`already has a folder`),
			},
			{
				Config:      folderConfig(f, `  path = "/tfacc-s/notes.txt"`),
				ExpectError: regexp.MustCompile(`already has a file`),
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.CreateFolder.create"); n != 0 {
		t.Fatalf("%d creates were sent", n)
	}
}

func TestFileStationFolderParentMustExistUnlessAsked(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      folderConfig(f, `  path = "/tfacc-s/a/b"`),
				ExpectError: regexp.MustCompile(`(?s)Parent folder is missing.*/tfacc-s/a does not exist`),
			},
			{
				Config: folderConfig(f, `
  path                = "/tfacc-s/a/b"
  create_parents      = true
  deletion_protection = false
`),
				Check: isFolder(f, "/tfacc-s/a/b"),
			},
		},
	})
}

func TestFileStationFolderDeletesOnlyWhenUnprotectedAndEmpty(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	protected := folderConfig(f, `  path = "/tfacc-s/app"`)
	unprotected := folderConfig(f, `
  path                = "/tfacc-s/app"
  deletion_protection = false
`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
		Steps: []resource.TestStep{
			{Config: protected},
			{
				Config:      protected,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{Config: unprotected},
			{
				PreConfig:   func() { f.AddFile("/tfacc-s/app/data.txt", []byte("keep me")) },
				Config:      unprotected,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Folder is not empty.*holds 1 entries`),
			},
			{
				PreConfig: func() {
					if _, ok := f.FileContent("/tfacc-s/app/data.txt"); !ok || !f.IsFolder("/tfacc-s/app") {
						t.Fatal("the refused destroy deleted the folder or its content")
					}

					f.RemovePath("/tfacc-s/app/data.txt")
				},
				Config: unprotected,
			},
		},
	})
}

func TestFileStationFolderMissingIsCreatedAgain(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.RemovePath("/tfacc-s/app") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{Config: config, Check: isFolder(f, "/tfacc-s/app")},
		},
	})
}

func TestFileStationFolderInvalidPath(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	for _, p := range []string{"tfacc-s/app", "/tfacc-s", "/tfacc-s/app/", "/tfacc-s/../x", `/tfacc-s/a\b`} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					PlanOnly:    true,
					Config:      folderConfig(f, fmt.Sprintf("  path = %q", p)),
					ExpectError: regexp.MustCompile(`Invalid path`),
				}},
			})
		})
	}
}

// While its shared folder is unavailable, a folder stays in state and plans
// change nothing; once the shared folder is back, it reads as before. DSM
// reports every path under a missing shared folder missing, which alone would
// drop the folder from state.
func TestFileStationFolderHeldWhileShareIsUnavailable(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")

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

	if n := f.Calls("SYNO.FileStation.CreateFolder.create"); n != 1 {
		t.Fatalf("%d creates were sent, want 1", n)
	}
}

// An import of a path DSM does not have fails, whether or not its shared
// folder exists: a folder that was never seen is not held.
func TestFileStationFolderImportOfMissingPathFails(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	for _, p := range []string{"/tfacc-s/nope", "/tfacc-gone/nope"} {
		t.Run(p, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:        folderConfig(f, fmt.Sprintf("  path = %q", p)),
					ResourceName:  "synology_filestation_folder.test",
					ImportState:   true,
					ImportStateId: p,
					ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
				}},
			})
		})
	}
}

// A destroy while the shared folder is unavailable fails instead of forgetting
// the folder, which may still be there; once the shared folder is back, the
// destroy deletes it.
func TestFileStationFolderDeleteWaitsForItsShare(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")

	var saved map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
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

func TestFileStationFolderImportRefusesAnInvalidPath(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        folderConfig(f, "  path = \"/tfacc-s/app\""),
			ResourceName:  "synology_filestation_folder.test",
			ImportState:   true,
			ImportStateId: "tfacc-s/app",
			ExpectError:   regexp.MustCompile(`Invalid import path`),
		}},
	})
}

// A create whose reply was lost although DSM acted is read back and saved as
// tainted, never sent again. The post-test destroy only removes the folder if
// it was saved.
func TestFileStationFolderCreateWithLostReplyIsNotResent(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/lost"),
		Steps: []resource.TestStep{{
			PreConfig:   func() { f.FailAfterOnce("SYNO.FileStation.CreateFolder.create", 117) },
			Config:      folderConfig(f, "  path = \"/tfacc-s/lost\"\n  deletion_protection = false"),
			ExpectError: regexp.MustCompile(`DSM folder created, but the reply was lost`),
		}},
	})

	if n := f.Calls("SYNO.FileStation.CreateFolder.create"); n != 1 {
		t.Fatalf("create sent %d times, want 1", n)
	}
}

// A file where the managed folder was is an error, and nothing is deleted.
func TestFileStationFolderReplacedByAFile(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.RemovePath("/tfacc-s/app")
					f.AddFile("/tfacc-s/app", []byte("not a folder"))
				},
				Config:      config,
				ExpectError: regexp.MustCompile(`A file is where the folder was`),
			},
			{
				PreConfig: func() {
					if !f.PathExists("/tfacc-s/app") || f.IsFolder("/tfacc-s/app") {
						t.Fatal("the file was changed")
					}

					f.RemovePath("/tfacc-s/app")
				},
				Config: config,
			},
		},
	})
}

// A folder whose creation time DSM shows differently since the last refresh
// (here set in the fake; on DSM, a folder made again outside Terraform),
// renamed by a plan made without a refresh: the rename returns the time it
// planned, and the next refresh records DSM's.
func TestFileStationFolderRenamedWithoutRefreshKeepsThePlannedTime(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	var planned string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{
				Config: folderConfig(f, "  path = \"/tfacc-s/a\"\n  deletion_protection = false"),
				Check: resource.TestCheckResourceAttrWith("synology_filestation_folder.test", "created_time", func(v string) error {
					planned = v
					f.SetCrtime("/tfacc-s/a", f.Crtime("/tfacc-s/a")-3600)

					return nil
				}),
			},
			{
				Config: folderConfig(f, "  path = \"/tfacc-s/b\"\n  deletion_protection = false"),
				Check: resource.TestCheckResourceAttrWith("synology_filestation_folder.test", "created_time", func(v string) error {
					if v != planned {
						return fmt.Errorf("created_time is %s, want the planned %s", v, planned)
					}

					return nil
				}),
			},
			{
				RefreshState: true,
				Check: resource.TestCheckResourceAttrWith("synology_filestation_folder.test", "created_time", func(v string) error {
					if want := time.Unix(f.Crtime("/tfacc-s/b"), 0).UTC().Format(time.RFC3339); v != want {
						return fmt.Errorf("created_time is %s after a refresh, want DSM's %s", v, want)
					}

					return nil
				}),
			},
		},
	})
}

// force_destroy deletes a folder with contents; the recycle bin keeps them.
// A folder that holds a mount point is never deleted recursively.
func TestFileStationFolderForceDestroy(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false\n  force_destroy = true")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check:  resource.TestCheckResourceAttr("synology_filestation_folder.test", "force_destroy", "true"),
			},
			{
				PreConfig: func() {
					f.AddFile("/tfacc-s/app/x/y/data.bin", []byte{0, 1})
					f.AddFile("/tfacc-s/app/iso/image.iso", []byte("iso"))
					f.AddFolder("/tfacc-s/app/mnt")
					f.MountISO("/tfacc-s/app/iso/image.iso", "/tfacc-s/app/mnt")
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Folder holds a mount point`),
			},
			{
				PreConfig: func() {
					if !f.PathExists("/tfacc-s/app/x/y/data.bin") {
						t.Fatal("the refused destroy deleted content")
					}

					f.UnmountISO("/tfacc-s/app/mnt")
					f.SetTaskPolls(1)
				},
				Config:  config,
				Destroy: true,
				Check: func(*terraform.State) error {
					if _, ok := f.FileContent("/tfacc-s/#recycle/app/x/y/data.bin"); !ok {
						return fmt.Errorf("the recycle bin does not hold the deleted content")
					}

					return nil
				},
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Delete.start"); n != 1 {
		t.Errorf("%d recursive deletes were sent, want 1", n)
	}
}

// A folder that another folder replaced at its path after state last read it
// is not deleted by a destroy planned without a refresh.
func TestFileStationFolderDeleteRefusesAnotherFolder(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: folderConfig(f, `  path = "/tfacc-s/app"
  deletion_protection = false`)},
			{
				PreConfig: func() {
					f.RemovePath("/tfacc-s/app")
					f.AddFolder("/tfacc-s/app")
				},
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`Another folder is at the path`),
			},
			// A refresh reads what is there now; the destroy after it deletes
			// it.
			{RefreshState: true, ExpectNonEmptyPlan: true},
		},
	})
}

// A file that took a folder's path after state last read it is not deleted by
// a destroy planned without a refresh.
func TestFileStationFolderDeleteRefusesAFile(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")},
			{
				PreConfig: func() {
					f.RemovePath("/tfacc-s/app")
					f.AddFile("/tfacc-s/app", []byte("theirs"))
				},
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`(?s)A file is where the folder was.*so\s+it\s+is\s+not\s+deleted`),
			},
			{
				PreConfig: func() {
					if got, _ := f.FileContent("/tfacc-s/app"); string(got) != "theirs" {
						t.Errorf("the file holds %q", got)
					}

					f.RemovePath("/tfacc-s/app")
				},
				Config: acctest.FakeConfig(f, ""),
			},
		},
	})
}

// An update that sends DSM nothing still needs the folder: one deleted since
// the last refresh is reported missing, and one whose shared folder is
// unavailable is not.
func TestFileStationFolderUpdateNeedsTheFolder(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false")
	changed := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false\n  force_destroy = true")

	var saved map[string]any

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { saved = f.RemoveShare("tfacc-s") },
				Config:      changed,
				ExpectError: regexp.MustCompile(`(?s)Shared folder is unavailable.*cannot\s+be\s+updated`),
			},
			{
				PreConfig: func() {
					f.AddShare(saved)
					f.RemovePath("/tfacc-s/app")
				},
				Config:      changed,
				ExpectError: regexp.MustCompile(`Folder is missing on DSM`),
			},
			{RefreshState: true, ExpectNonEmptyPlan: true},
		},
	})
}

// A recursive delete whose outcome DSM did not report (its start's reply
// lost, or the task dropped before its status said it finished) is decided by
// reading DSM until the read-back budget runs out: DSM can still be deleting
// when the first read finds the folder.
func TestFileStationFolderForceDestroyWithAnUnknownOutcome(t *testing.T) {
	t.Parallel()

	const start, status = "SYNO.FileStation.Delete.start", "SYNO.FileStation.Delete.status"

	for _, tc := range []struct {
		name   string
		inject func(f *dsmfake.Fake)
		// gone is whether DSM finishes the delete within the budget.
		gone bool
		err  string
	}{
		{"start reply lost", func(f *dsmfake.Fake) { f.FailAfterOnce(start, 100) }, true, ""},
		{"task dropped", func(f *dsmfake.Fake) { f.FailOnce(status, 599) }, true, ""},
		{"task dropped, folder still there", func(f *dsmfake.Fake) { f.FailOnce(status, 599) }, false,
			`(?s)Deleting DSM folder.*no\s+longer\s+has\s+the\s+task`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false\n  force_destroy = true")

			destroy := resource.TestStep{
				PreConfig: func() {
					f.AddFile("/tfacc-s/app/data.txt", []byte("x"))
					tc.inject(f)

					created := f.Crtime("/tfacc-s/app")

					// The fake deletes at the start: put the same folder back,
					// as one DSM has not deleted yet.
					f.AfterOnce(start, func() {
						f.AddFolder("/tfacc-s/app")
						f.SetCrtime("/tfacc-s/app", created)

						if tc.gone {
							time.AfterFunc(200*time.Millisecond, func() { f.RemovePath("/tfacc-s/app") })
						}
					})
				},
				Config:  config,
				Destroy: true,
			}

			if tc.err != "" {
				destroy.ExpectError = regexp.MustCompile(tc.err)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             pathGone(f, "/tfacc-s/app"),
				Steps:                    []resource.TestStep{{Config: config}, destroy},
			})

			if n := f.Calls(start); n != 1 {
				t.Errorf("%d recursive deletes were sent, want 1", n)
			}
		})
	}
}

// A recursive delete that fails part way keeps the folder in state, and the
// next destroy deletes what is left.
func TestFileStationFolderPartlyDeleted(t *testing.T) {
	t.Parallel()

	const start = "SYNO.FileStation.Delete.start"

	f := fileStationFake(t)
	config := folderConfig(f, "  path = \"/tfacc-s/app\"\n  deletion_protection = false\n  force_destroy = true")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/app"),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					f.AddFile("/tfacc-s/app/a.txt", []byte("a"))

					created := f.Crtime("/tfacc-s/app")

					f.AfterOnce(start, func() {
						f.AddFile("/tfacc-s/app/b.txt", []byte("b"))
						f.SetCrtime("/tfacc-s/app", created)
						f.FailTasks()
					})
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`The folder was partly deleted`),
			},
		},
	})

	if n := f.Calls(start); n != 2 {
		t.Errorf("%d recursive deletes were sent, want 2", n)
	}
}
