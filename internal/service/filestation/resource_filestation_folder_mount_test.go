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
				ExpectError: regexp.MustCompile(`(?s)Folder is not empty.*is\s+a\s+mount\s+point`),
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
