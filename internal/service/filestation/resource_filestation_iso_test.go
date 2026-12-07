package filestation_test

import (
	"crypto/md5" //nolint:gosec // compared with the provider's digest
	"encoding/hex"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/iso"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func md5Of(b []byte) string {
	sum := md5.Sum(b) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

func seedImage(t *testing.T, userData, metaData string) []byte {
	t.Helper()

	img, err := iso.Build("cidata", []iso.File{{Path: "user-data", Data: []byte(userData)}, {Path: "meta-data", Data: []byte(metaData)}})
	if err != nil {
		t.Fatal(err)
	}

	return img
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

func cloudInitConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_cloud_init\" \"test\" {\n"+body+"\n}\n")
}

func TestFileStationCloudInitLifecycle(t *testing.T) {
	t.Parallel()

	f := twoShareFake(t)
	f.AddFolder("/tfacc-t/vm")
	name := "synology_filestation_cloud_init.test"

	config := func(p, userData string) string {
		return cloudInitConfig(f, fmt.Sprintf("  path      = %q\n  user_data = %q\n  meta_data = \"instance-id: one\"", p, userData))
	}

	one := seedImage(t, "#cloud-config\nhostname: one\n", "instance-id: one")
	two := seedImage(t, "#cloud-config\nhostname: two\n", "instance-id: one")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-t/vm/seed.iso"),
		Steps: []resource.TestStep{
			{
				Config: config("/tfacc-s/seed.iso", "#cloud-config\nhostname: one\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectKnownValue(name, tfjsonpath.New("md5"), knownvalue.StringExact(md5Of(one))),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					holdsImage(f, "/tfacc-s/seed.iso", one),
					resource.TestCheckResourceAttr(name, "md5", md5Of(one)),
					resource.TestCheckResourceAttr(name, "size", fmt.Sprint(len(one))),
					resource.TestCheckResourceAttr(name, "real_path", "/volume1/tfacc-s/seed.iso"),
				),
			},
			{
				// An image changed outside Terraform plans an upload ...
				PreConfig:          func() { f.AddFile("/tfacc-s/seed.iso", []byte("other")) },
				Config:             config("/tfacc-s/seed.iso", "#cloud-config\nhostname: one\n"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config("/tfacc-s/seed.iso", "#cloud-config\nhostname: one\n"),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", one),
			},
			{
				// ... and so does a change of input, also with a move.
				Config: config("/tfacc-t/vm/seed.iso", "#cloud-config\nhostname: two\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(pathGone(f, "/tfacc-s/seed.iso"), holdsImage(f, "/tfacc-t/vm/seed.iso", two)),
			},
			{
				// An import reads the digest; the configuration then plans an
				// update that uploads nothing, the image being the same.
				Config:          config("/tfacc-t/vm/seed.iso", "#cloud-config\nhostname: two\n"),
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
				ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionUpdate),
				}},
				ExpectNonEmptyPlan: true,
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Upload.upload"); n != 3 {
		t.Errorf("%d uploads were sent, want 3", n)
	}
}

// With user_data_wo, nothing of the input reaches plan or state, and the
// image is sent when its version changes.
func TestFileStationCloudInitWriteOnly(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	name := "synology_filestation_cloud_init.test"

	config := func(userData string, version int) string {
		return cloudInitConfig(f, fmt.Sprintf("  path = \"/tfacc-s/seed.iso\"\n  user_data_wo = %q\n  user_data_wo_version = %d", userData, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config("#cloud-config\npassword: one\n", 1),
				Check: resource.ComposeAggregateTestCheckFunc(
					holdsImage(f, "/tfacc-s/seed.iso", seedImage(t, "#cloud-config\npassword: one\n", "")),
					resource.TestCheckNoResourceAttr(name, "md5"),
					resource.TestCheckNoResourceAttr(name, "user_data_wo"),
					resource.TestCheckResourceAttrSet(name, "size"),
				),
			},
			{Config: config("#cloud-config\npassword: two\n", 1), PlanOnly: true},
			{
				Config: config("#cloud-config\npassword: two\n", 2),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", seedImage(t, "#cloud-config\npassword: two\n", "")),
			},
		},
	})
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

func TestFileStationImageValidation(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	for want, config := range map[string]string{
		`Invalid volume label`:     isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"has space\""),
		`Invalid image path`:       isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"l\"\n  files = { \"/abs\" = \"x\" }"),
		`Path given twice`:         isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"l\"\n  files = { \"a\" = \"x\" }\n  files_base64 = { \"a\" = \"eA==\" }"),
		`Invalid base64`:           isoConfig(f, "  path = \"/tfacc-s/a.iso\"\n  volume_label = \"l\"\n  files_base64 = { \"a\" = \"!!\" }"),
		`Conflicting user data`:    cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data = \"x\"\n  user_data_wo = \"y\"\n  user_data_wo_version = 1"),
		`Missing user data`:        cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\""),
		`Missing user_data_wo_ver`: cloudInitConfig(f, "  path = \"/tfacc-s/a.iso\"\n  user_data_wo = \"y\""),
		`Invalid path`:             cloudInitConfig(f, "  path = \"/tfacc-s\"\n  user_data = \"x\""),
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(want)}},
			})
		})
	}
}

func mountConfig(f *dsmfake.Fake, auto bool) string {
	return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}

resource "synology_filestation_folder" "mnt" {
  path                = "/tfacc-s/mnt"
  deletion_protection = false
}

resource "synology_filestation_iso_mount" "test" {
  source      = synology_filestation_iso.image.path
  mount_point = synology_filestation_folder.mnt.path
  auto_mount  = %v
}
`, auto))
}

func TestFileStationISOMount(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")
	name := "synology_filestation_iso_mount.test"

	mounted := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if src, ok := f.MountedImage("/tfacc-s/mnt"); ok != want || (ok && src != "/tfacc-s/img/data.iso") {
				return fmt.Errorf("mount on /tfacc-s/mnt = %q, %v; want %v", src, ok, want)
			}

			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             mounted(false),
		Steps: []resource.TestStep{
			{
				Config: mountConfig(f, false),
				Check: resource.ComposeAggregateTestCheckFunc(
					mounted(true),
					resource.TestCheckResourceAttr(name, "id", "/tfacc-s/mnt"),
					resource.TestCheckResourceAttr(name, "real_path", "/volume1/tfacc-s/mnt"),
					resource.TestCheckResourceAttr(name, "auto_mount", "false"),
				),
			},
			{
				// Unmounted outside Terraform: mounted again.
				PreConfig: func() { f.UnmountISO("/tfacc-s/mnt") },
				Config:    mountConfig(f, false),
				Check:     mounted(true),
			},
			{
				Config: mountConfig(f, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.TestCheckResourceAttr(name, "auto_mount", "true"),
			},
			{
				Config:            mountConfig(f, true),
				ResourceName:      name,
				ImportState:       true,
				ImportStateId:     "/tfacc-s/mnt",
				ImportStateVerify: true,
			},
			{
				Config:          mountConfig(f, true),
				ResourceName:    name,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
		},
	})
}

func TestFileStationISOMountRefusals(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFile("/tfacc-s/img/data.iso", []byte("iso"))
	f.AddFile("/tfacc-s/full/x.txt", []byte("x"))
	f.AddFolder("/tfacc-s/taken")
	f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/taken")
	f.AddFile("/tfacc-s/img/text.txt", []byte("not an image"))
	f.AddFolder("/tfacc-s/empty")

	config := func(source, point string) string {
		return acctest.FakeConfig(f, fmt.Sprintf("\nresource \"synology_filestation_iso_mount\" \"test\" {\n  source = %q\n  mount_point = %q\n}\n", source, point))
	}

	for want, c := range map[string]string{
		`Mount point is not empty`:    config("/tfacc-s/img/data.iso", "/tfacc-s/full"),
		`Already a mount point`:       config("/tfacc-s/img/data.iso", "/tfacc-s/taken"),
		`Mount point is missing`:      config("/tfacc-s/img/data.iso", "/tfacc-s/nope"),
		`Image is missing`:            config("/tfacc-s/img/nope.iso", "/tfacc-s/empty"),
		`DSM could not mount`:         config("/tfacc-s/img/text.txt", "/tfacc-s/empty"),
		`(?s)Invalid path.*mount_poi`: config("/tfacc-s/img/data.iso", "/tfacc-s"),
	} {
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: acctest.FakeFactories(f),
			Steps:                    []resource.TestStep{{Config: c, ExpectError: regexp.MustCompile(want)}},
		})
	}

	if n := f.Calls("SYNO.FileStation.Mount.mount_iso"); n != 1 {
		t.Errorf("%d mounts were sent, want 1: only DSM can tell a file is not an image", n)
	}
}

// A mount whose reply was lost is read, never sent again, and saved tainted.
func TestFileStationISOMountLostReply(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")
	f.FailAfterOnce("SYNO.FileStation.Mount.mount_iso", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      mountConfig(f, false),
				ExpectError: regexp.MustCompile(`reply was lost`),
			},
			{
				// Tainted: unmounted and mounted again.
				Config: mountConfig(f, false),
				Check: func(*terraform.State) error {
					if _, ok := f.MountedImage("/tfacc-s/mnt"); !ok {
						return fmt.Errorf("not mounted")
					}

					return nil
				},
			},
		},
	})

	if n := f.Calls("SYNO.FileStation.Mount.mount_iso"); n != 2 {
		t.Errorf("%d mounts were sent, want 2: the lost one and the replacement", n)
	}
}

// With user_data_wo, a change of meta_data, network_config or vendor_data
// builds and uploads the image again, with the same user data: only the
// user data waits for a new user_data_wo_version.
func TestFileStationCloudInitWriteOnlyOtherFilesChange(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	const userData = "#cloud-config\n"

	config := func(extra string) string {
		return cloudInitConfig(f, fmt.Sprintf("  path = \"/tfacc-s/seed.iso\"\n  user_data_wo = %q\n  user_data_wo_version = 1\n", userData)+extra)
	}

	image := func(metaData string, more ...iso.File) []byte {
		img, err := iso.Build("cidata", append([]iso.File{{Path: "user-data", Data: []byte(userData)}, {Path: "meta-data", Data: []byte(metaData)}}, more...))
		if err != nil {
			t.Fatal(err)
		}

		return img
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(`  meta_data = "instance-id: one"`),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", image("instance-id: one")),
			},
			{
				Config: config(`  meta_data = "instance-id: two"`),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", image("instance-id: two")),
			},
			{
				Config: config("  meta_data = \"instance-id: two\"\n  network_config = \"version: 2\""),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", image("instance-id: two", iso.File{Path: "network-config", Data: []byte("version: 2")})),
			},
			{
				Config: config("  meta_data = \"instance-id: two\"\n  vendor_data = \"#cloud-config\""),
				Check:  holdsImage(f, "/tfacc-s/seed.iso", image("instance-id: two", iso.File{Path: "vendor-data", Data: []byte("#cloud-config")})),
			},
			// Nothing changed: nothing is planned.
			{Config: config("  meta_data = \"instance-id: two\"\n  vendor_data = \"#cloud-config\""), PlanOnly: true},
		},
	})
}

// A mount DSM lists as failed (its mount at boot failed) is not mounted: the
// next plan mounts the image again, and the apply waits for a working mount.
func TestFileStationISOMountFailedAtBoot(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")
	name := "synology_filestation_iso_mount.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: mountConfig(f, true)},
			{
				PreConfig:          func() { f.FailMount("/tfacc-s/mnt") },
				Config:             mountConfig(f, true),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: mountConfig(f, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate),
				}},
				Check: func(*terraform.State) error {
					if !f.IsMountPoint("/tfacc-s/mnt") {
						return fmt.Errorf("/tfacc-s/mnt is not mounted")
					}

					return nil
				},
			},
		},
	})
}

// A mounted folder lists what the image holds, as DSM does: a folder an
// image was mounted on outside Terraform is not empty, and is not deleted.
func TestFileStationFolderWithAMountIsNotEmpty(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	image := `
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}
`
	folder := `
resource "synology_filestation_folder" "mnt" {
  path                = "/tfacc-s/mnt"
  deletion_protection = false
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, image+folder),
				Check: func(*terraform.State) error {
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")

					if !f.PathExists("/tfacc-s/mnt/readme.txt") {
						return fmt.Errorf("the mounted folder does not list the image's file")
					}

					return nil
				},
			},
			{
				Config:      acctest.FakeConfig(f, image),
				ExpectError: regexp.MustCompile(`Folder is not empty`),
			},
			{
				PreConfig: func() { f.UnmountISO("/tfacc-s/mnt") },
				Config:    acctest.FakeConfig(f, image),
				Check:     pathGone(f, "/tfacc-s/mnt"),
			},
		},
	})
}

// While an image is mounted on a folder, DSM shows the image root's times for
// the folder. A refresh then keeps the folder's own creation time, so the
// folder, unmounted first, is deleted by a destroy that does not refresh (as
// the test framework's own is).
func TestFileStationMountPointKeepsItsCreationTime(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	var crtime int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/mnt"),
		Steps: []resource.TestStep{
			{Config: mountConfig(f, false), Check: crtimeKept(f, "/tfacc-s/mnt", &crtime)},
			{
				RefreshState: true,
				Check: func(s *terraform.State) error {
					want := time.Unix(crtime, 0).UTC().Format(time.RFC3339)
					if got := s.RootModule().Resources["synology_filestation_folder.mnt"].Primary.Attributes["created_time"]; got != want {
						return fmt.Errorf("the mount point's created_time is %s after a refresh, want its own %s", got, want)
					}

					return nil
				},
			},
		},
	})
}

// A folder imported while an image is mounted on it has no creation time of
// its own to record (DSM shows the image's), so it records none: destroying
// it with its mount in one apply unmounts, then deletes the folder, whose own
// time is back, without taking it for another folder.
func TestFileStationImportedMountPointDestroyedWithItsMount(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	image := `
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}
`
	imports := `
import {
  to = synology_filestation_folder.mnt
  id = "/tfacc-s/mnt"
}

import {
  to = synology_filestation_iso_mount.test
  id = "/tfacc-s/mnt"
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/img/data.iso"),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, image)},
			{
				PreConfig: func() {
					f.AddFolder("/tfacc-s/mnt")
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")
				},
				Config: mountConfig(f, false) + imports,
				Check:  resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{Config: mountConfig(f, false), PlanOnly: true},
			{
				Config: acctest.FakeConfig(f, image),
				Check:  pathGone(f, "/tfacc-s/mnt"),
			},
		},
	})
}

// A state that recorded the image's time for a mounted folder, as a refresh
// by an earlier version of the provider did, holds no time of the folder's
// own: the next read while mounted drops it, and destroying the folder with
// its mount in one apply completes.
func TestFileStationMountPointWithTheImagesTimeInState(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	// The time the provider's ISO builder gives every image's root folder.
	imageRoot := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

	image := `
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}
`
	folder := `
resource "synology_filestation_folder" "mnt" {
  path                = "/tfacc-s/mnt"
  deletion_protection = false
}
`
	importMount := `
import {
  to = synology_filestation_iso_mount.test
  id = "/tfacc-s/mnt"
}
`

	var own int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/img/data.iso"),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, image+folder),
				Check: func(*terraform.State) error {
					own = f.Crtime("/tfacc-s/mnt")
					f.SetCrtime("/tfacc-s/mnt", imageRoot.Unix())

					return nil
				},
			},
			{
				// State takes the image's time, as if read while mounted;
				// then the folder's own time is back, and the image is
				// mounted on it.
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.mnt", "created_time", imageRoot.Format(time.RFC3339)),
					func(*terraform.State) error {
						f.SetCrtime("/tfacc-s/mnt", own)
						f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")

						return nil
					},
				),
			},
			{
				Config: mountConfig(f, false) + importMount,
				Check:  resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{
				Config: acctest.FakeConfig(f, image),
				Check:  pathGone(f, "/tfacc-s/mnt"),
			},
		},
	})
}

// mountedImage is an image for the folder /tfacc-s/mnt to have mounted.
const mountedImage = `
resource "synology_filestation_iso" "image" {
  path         = "/tfacc-s/img/data.iso"
  volume_label = "data"
  files        = { "readme.txt" = "hello" }
}
`

// mountedFolder is the folder /tfacc-s/mnt, at path, with force_destroy.
func mountedFolder(path string, force bool) string {
	return fmt.Sprintf(`
resource "synology_filestation_folder" "mnt" {
  path                = %q
  deletion_protection = false
  force_destroy       = %v
}
`, path, force)
}

const importMountedFolder = `
import {
  to = synology_filestation_folder.mnt
  id = "/tfacc-s/mnt"
}
`

const importMountedImage = `
import {
  to = synology_filestation_iso_mount.test
  id = "/tfacc-s/mnt"
}
`

// createdTimeIs checks the folder's created_time against the creation time
// the fake gives the folder at p.
func createdTimeIs(f *dsmfake.Fake, p string) resource.TestCheckFunc {
	return resource.TestCheckResourceAttrWith("synology_filestation_folder.mnt", "created_time", func(v string) error {
		if want := time.Unix(f.Crtime(p), 0).UTC().Format(time.RFC3339); v != want {
			return fmt.Errorf("created_time is %s, want the folder's own %s", v, want)
		}

		return nil
	})
}

// A state holding the image's time for a mounted folder (as an earlier
// version of the provider recorded it), and a change of a Terraform-side
// attribute planned without a refresh: the apply returns the time it
// planned, and a refresh after the unmount records the folder's own.
func TestFileStationMountedFolderChangedWithoutRefresh(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	imageRoot := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)

	var own int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		CheckDestroy:             pathGone(f, "/tfacc-s/mnt"),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", false)),
				Check: func(*terraform.State) error {
					own = f.Crtime("/tfacc-s/mnt")
					f.SetCrtime("/tfacc-s/mnt", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Unix())

					return nil
				},
			},
			{
				RefreshState: true,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.mnt", "created_time", imageRoot),
					func(*terraform.State) error {
						f.SetCrtime("/tfacc-s/mnt", own)
						f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")

						return nil
					},
				),
			},
			{
				Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", true)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.mnt", "force_destroy", "true"),
					resource.TestCheckResourceAttr("synology_filestation_folder.mnt", "created_time", imageRoot),
				),
			},
			{
				PreConfig:    func() { f.UnmountISO("/tfacc-s/mnt") },
				RefreshState: true,
				Check:        createdTimeIs(f, "/tfacc-s/mnt"),
			},
		},
	})
}

// A folder imported while mounted has no creation time. One refreshing apply
// that destroys the mount and changes the folder in place returns the null
// it planned; the next refresh records the folder's own time.
func TestFileStationImportedMountPointUnmountedAndChanged(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/mnt"),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, mountedImage)},
			{
				PreConfig: func() {
					f.AddFolder("/tfacc-s/mnt")
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")
				},
				Config: mountConfig(f, false) + importMountedFolder + importMountedImage,
				Check:  resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{
				Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", true)),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_filestation_folder.mnt", "force_destroy", "true"),
					resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
				),
			},
			{RefreshState: true, Check: createdTimeIs(f, "/tfacc-s/mnt")},
			{Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", true)), PlanOnly: true},
		},
	})
}

// The same, with the image unmounted outside Terraform and the change planned
// without a refresh.
func TestFileStationImportedMountPointUnmountedOutsideAndChangedWithoutRefresh(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		AdditionalCLIOptions:     &resource.AdditionalCLIOptions{Plan: resource.PlanOptions{NoRefresh: true}},
		CheckDestroy:             pathGone(f, "/tfacc-s/mnt"),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, mountedImage)},
			{
				PreConfig: func() {
					f.AddFolder("/tfacc-s/mnt")
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")
				},
				Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", false)) + importMountedFolder,
				Check:  resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{
				PreConfig: func() { f.UnmountISO("/tfacc-s/mnt") },
				Config:    acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/mnt", true)),
				Check:     resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{RefreshState: true, Check: createdTimeIs(f, "/tfacc-s/mnt")},
		},
	})
}

// A folder imported while mounted, renamed in its shared folder in the apply
// that destroys the mount: the move plans the time as unknown, and records
// the folder's own.
func TestFileStationImportedMountPointUnmountedAndRenamed(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             pathGone(f, "/tfacc-s/renamed"),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, mountedImage)},
			{
				PreConfig: func() {
					f.AddFolder("/tfacc-s/mnt")
					f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/mnt")
				},
				Config: mountConfig(f, false) + importMountedFolder + importMountedImage,
				Check:  resource.TestCheckNoResourceAttr("synology_filestation_folder.mnt", "created_time"),
			},
			{
				Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/renamed", false)),
				Check:  createdTimeIs(f, "/tfacc-s/renamed"),
			},
			{Config: acctest.FakeConfig(f, mountedImage+mountedFolder("/tfacc-s/renamed", false)), PlanOnly: true},
		},
	})
}

// A mount DSM accepts but lists as failed is no mount: the create fails and
// saves nothing, and the next apply mounts the image again.
func TestFileStationISOMountListedAsFailedAfterCreate(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/img")
	name := "synology_filestation_iso_mount.test"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				PreConfig:   func() { f.MountFailsOnce("/tfacc-s/mnt") },
				Config:      mountConfig(f, true),
				ExpectError: regexp.MustCompile(`DSM lists the mount as failed`),
			},
			{
				Config:             mountConfig(f, true),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionCreate),
				}},
			},
			{
				Config: mountConfig(f, true),
				Check: func(*terraform.State) error {
					if !f.IsMountPoint("/tfacc-s/mnt") {
						return fmt.Errorf("/tfacc-s/mnt is not mounted")
					}

					return nil
				},
			},
		},
	})
}
