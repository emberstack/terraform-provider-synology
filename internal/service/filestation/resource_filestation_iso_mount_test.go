package filestation_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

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

// singleMount is one mount of source on point, with nothing else managed.
func singleMount(f *dsmfake.Fake, source, point string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("\nresource \"synology_filestation_iso_mount\" \"test\" {\n  source = %q\n  mount_point = %q\n}\n", source, point))
}

func TestFileStationISOMountRefusals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, source, point string
		off                 bool
		// sent is how many mounts reach DSM: only it can tell that a file is
		// not an image.
		sent int
		want string
	}{
		{name: "folder with a file", source: "/tfacc-s/img/data.iso", point: "/tfacc-s/full", want: `Mount point is not empty`},
		{name: "mount point", source: "/tfacc-s/img/data.iso", point: "/tfacc-s/taken", want: `Already a mount point`},
		{name: "missing folder", source: "/tfacc-s/img/data.iso", point: "/tfacc-s/nope", want: `Mount point is missing`},
		{name: "missing image", source: "/tfacc-s/img/nope.iso", point: "/tfacc-s/empty", want: `Image is missing`},
		{name: "not an image", source: "/tfacc-s/img/text.iso", point: "/tfacc-s/empty", sent: 1, want: `DSM could not mount`},
		{name: "shared folder", source: "/tfacc-s/img/data.iso", point: "/tfacc-s", want: `(?s)Invalid path.*mount_point`},
		{name: "mounts turned off", source: "/tfacc-s/img/data.iso", point: "/tfacc-s/empty", off: true, want: `ISO mounts are turned off`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFile("/tfacc-s/img/data.iso", seedImage(t, "x", ""))
			f.AddFile("/tfacc-s/img/text.iso", []byte("not an image"))
			f.AddFile("/tfacc-s/full/x.txt", []byte("x"))
			f.AddFolder("/tfacc-s/empty")
			f.AddFolder("/tfacc-s/taken")
			f.MountISO("/tfacc-s/img/data.iso", "/tfacc-s/taken")
			f.AllowISOMounts(!tc.off)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: singleMount(f, tc.source, tc.point), ExpectError: regexp.MustCompile(tc.want)}},
			})

			if n := f.Calls("SYNO.FileStation.Mount.mount_iso"); n != tc.sent {
				t.Errorf("%d mounts were sent, want %d", n, tc.sent)
			}
		})
	}
}

func TestFileStationISOMountImportRefusesAnInvalidPath(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:        singleMount(f, "/tfacc-s/data.iso", "/tfacc-s/mnt"),
			ResourceName:  "synology_filestation_iso_mount.test",
			ImportState:   true,
			ImportStateId: "/tfacc-s",
			ExpectError:   regexp.MustCompile(`(?s)Invalid import path.*mount_point\s+to\s+import`),
		}},
	})
}

// A shared folder's directory on its volume need not have the shared folder's
// name. The configured source is then still the image DSM lists, also once the
// image was deleted under its mount; another image mounted in DSM is a change.
func TestFileStationISOMountSourceByRealPath(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)

	share := f.RemoveShare("tfacc-s")
	share["vol_path"] = "/volume1/nested"
	f.AddShare(share)

	f.AddFile("/tfacc-s/img/data.iso", seedImage(t, "one", ""))
	f.AddFile("/tfacc-s/img/other.iso", seedImage(t, "two", ""))
	f.AddFolder("/tfacc-s/mnt")

	name := "synology_filestation_iso_mount.test"
	config := singleMount(f, "/tfacc-s/img/data.iso", "/tfacc-s/mnt")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "source", "/tfacc-s/img/data.iso"),
					resource.TestCheckResourceAttr(name, "real_path", "/volume1/nested/tfacc-s/mnt"),
				),
			},
			{Config: config, PlanOnly: true},
			{PreConfig: func() { f.RemovePath("/tfacc-s/img/data.iso") }, Config: config, PlanOnly: true},
			{
				PreConfig: func() {
					f.AddFile("/tfacc-s/img/data.iso", seedImage(t, "one", ""))
					f.MountISO("/tfacc-s/img/other.iso", "/tfacc-s/mnt")
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(name, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: func(*terraform.State) error {
					if src, _ := f.MountedImage("/tfacc-s/mnt"); src != "/tfacc-s/img/data.iso" {
						return fmt.Errorf("%q is mounted", src)
					}

					return nil
				},
			},
		},
	})
}

// A mount that cannot be read back is not saved. Whether it was made is known
// only when DSM acknowledged it.
func TestFileStationISOMountUnread(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		lost bool
		want string
	}{
		{"acknowledged", false, `DSM ISO mount created, but not saved to state`},
		{"reply lost", true, `(?s)Mounting DSM image.*An ISO mount may exist`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)
			f.AddFile("/tfacc-s/data.iso", seedImage(t, "x", ""))
			f.AddFolder("/tfacc-s/mnt")

			if tc.lost {
				f.FailAfterOnce("SYNO.FileStation.Mount.mount_iso", 100)
			}

			f.AfterOnce("SYNO.FileStation.Mount.mount_iso", func() { f.FailOnce("SYNO.FileStation.Mount.List.get", 407) })

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: singleMount(f, "/tfacc-s/data.iso", "/tfacc-s/mnt"), ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			// Nothing in state: the test's destroy left the mount alone.
			if !f.IsMountPoint("/tfacc-s/mnt") {
				t.Error("the mount is gone")
			}
		})
	}
}

// A mount whose reply was lost is not taken for the one asked for when DSM
// lists another image there.
func TestFileStationISOMountLostReplyAnotherImage(t *testing.T) {
	t.Parallel()

	f := fileStationFake(t)
	f.AddFile("/tfacc-s/data.iso", seedImage(t, "one", ""))
	f.AddFile("/tfacc-s/other.iso", seedImage(t, "two", ""))
	f.AddFolder("/tfacc-s/mnt")

	f.FailAfterOnce("SYNO.FileStation.Mount.mount_iso", 100)
	f.AfterOnce("SYNO.FileStation.Mount.mount_iso", func() { f.MountISO("/tfacc-s/other.iso", "/tfacc-s/mnt") })

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: singleMount(f, "/tfacc-s/data.iso", "/tfacc-s/mnt"), ExpectError: regexp.MustCompile(`Another image is mounted`),
		}},
	})

	if src, _ := f.MountedImage("/tfacc-s/mnt"); src != "/tfacc-s/other.iso" {
		t.Errorf("%q is mounted; the other image's mount was not left alone", src)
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
