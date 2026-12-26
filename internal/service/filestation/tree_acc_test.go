package filestation_test

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()

	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	b[0], b[1] = 0xff, 0xfe // never valid UTF-8

	return b
}

// dsmBytes downloads p with the test's own client and compares it.
func dsmBytes(c *client.Client, p string, want []byte) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := dsmfilestation.Download(context.Background(), c, p)
		if err != nil {
			return fmt.Errorf("downloading %s: %w", p, err)
		}

		if md5Of(got) != md5Of(want) {
			return fmt.Errorf("%s holds %d bytes that differ from the %d expected", p, len(got), len(want))
		}

		return nil
	}
}

func dsmMissing(c *client.Client, p string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		_, found, err := dsmfilestation.Stat(context.Background(), c, p)
		if err != nil || found {
			return fmt.Errorf("%s: found %v, %v; want it gone", p, found, err)
		}

		return nil
	}
}

func sharesConfig(a, b, volume string) string {
	return fmt.Sprintf(`
resource "synology_share" "a" {
  name                = %q
  volume              = %q
  recycle_bin         = true
  deletion_protection = false
}

resource "synology_share" "b" {
  name                = %q
  volume              = %q
  recycle_bin         = false
  deletion_protection = false
}
`, a, volume, b, volume)
}

// TestAccFileStationTree covers binary content, digests, write-only base64,
// renames and moves (also between shared folders, with the folders and files
// inside following their parent, and a file renamed while its parent moves),
// import of a binary file, and a forced destroy into the recycle bin.
func TestAccFileStationTree(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	a, b := acctest.Prefix+token+"-tra", acctest.Prefix+token+"-trb"
	small, large, secret := randomBytes(t, 300), randomBytes(t, 2<<20), randomBytes(t, 64)

	config := func(root, leaf string) string {
		return acctest.LiveConfig(sharesConfig(a, b, volume) + fmt.Sprintf(`
resource "synology_filestation_folder" "root" {
  path                = "/${%s}/%s"
  deletion_protection = false
  force_destroy       = true
}

resource "synology_filestation_folder" "child" {
  path                = "${synology_filestation_folder.root.path}/child"
  deletion_protection = false
}

resource "synology_filestation_file" "small" {
  path           = "${synology_filestation_folder.child.path}/%s"
  content_base64 = %q
}

resource "synology_filestation_file" "large" {
  path           = "${synology_filestation_folder.child.path}/large.bin"
  content_base64 = %q
}

resource "synology_filestation_file" "secret" {
  path               = "${synology_filestation_folder.child.path}/secret.bin"
  content_base64_wo  = %q
  content_wo_version = 1
}
`, root, "app", leaf, base64.StdEncoding.EncodeToString(small), base64.StdEncoding.EncodeToString(large), base64.StdEncoding.EncodeToString(secret)))
	}

	first := "/" + a + "/app/child"
	second := "/" + b + "/app/child"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("synology_share.a.name", "small.bin"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmBytes(c, first+"/small.bin", small),
					dsmBytes(c, first+"/large.bin", large),
					dsmBytes(c, first+"/secret.bin", secret),
					resource.TestCheckResourceAttr("synology_filestation_file.small", "md5", md5Of(small)),
					resource.TestCheckResourceAttr("synology_filestation_file.large", "md5", md5Of(large)),
					resource.TestCheckResourceAttr("synology_filestation_file.large", "size", fmt.Sprint(len(large))),
					resource.TestCheckNoResourceAttr("synology_filestation_file.secret", "md5"),
					resource.TestCheckResourceAttr("synology_filestation_file.secret", "size", "64"),
				),
			},
			{
				// A large file changed outside Terraform shows as a diff,
				// found by DSM's digest.
				PreConfig: func() {
					changed := append([]byte(nil), large...)
					changed[1000] ^= 1

					if _, err := dsmfilestation.Upload(ctx, c, first+"/large.bin", changed, true, false); err != nil {
						t.Fatalf("changing the file: %v", err)
					}
				},
				Config:             config("synology_share.a.name", "small.bin"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config("synology_share.a.name", "small.bin"),
				Check:  dsmBytes(c, first+"/large.bin", large),
			},
			{
				// Rename a file in place.
				Config:           config("synology_share.a.name", "renamed.bin"),
				ConfigPlanChecks: expectUpdate("synology_filestation_file.small"),
				Check:            resource.ComposeAggregateTestCheckFunc(dsmMissing(c, first+"/small.bin"), dsmBytes(c, first+"/renamed.bin", small)),
			},
			{
				// Move the tree into the other shared folder; everything
				// inside follows in place.
				Config: config("synology_share.b.name", "renamed.bin"),
				ConfigPlanChecks: expectUpdate("synology_filestation_folder.root", "synology_filestation_folder.child",
					"synology_filestation_file.small", "synology_filestation_file.large", "synology_filestation_file.secret"),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMissing(c, "/"+a+"/app"),
					dsmBytes(c, second+"/renamed.bin", small),
					dsmBytes(c, second+"/large.bin", large),
					dsmBytes(c, second+"/secret.bin", secret),
					resource.TestCheckResourceAttr("synology_filestation_file.secret", "real_path", volume+second+"/secret.bin"),
				),
			},
			{
				Config:   config("synology_share.b.name", "renamed.bin"),
				PlanOnly: true,
			},
			{
				ResourceName:      "synology_filestation_file.small",
				ImportState:       true,
				ImportStateId:     second + "/renamed.bin",
				ImportStateVerify: true,
			},
			{
				// Back into the shared folder with the recycle bin, where a
				// forced destroy deletes files Terraform does not manage too,
				// with a file renamed in the same apply: the tree's move takes
				// it there under its old name, where it is found by its
				// content and creation time, and renamed.
				Config: config("synology_share.a.name", "small.bin"),
				Check:  resource.ComposeAggregateTestCheckFunc(dsmMissing(c, first+"/renamed.bin"), dsmBytes(c, first+"/small.bin", small)),
			},
			{
				PreConfig: func() {
					if _, err := dsmfilestation.Upload(ctx, c, "/"+a+"/app/unmanaged/deep.txt", []byte("deep"), false, true); err != nil {
						t.Fatalf("upload: %v", err)
					}
				},
				Config:  config("synology_share.a.name", "small.bin"),
				Destroy: true,
			},
		},
		CheckDestroy: func(*terraform.State) error { return nil },
	})
}

// TestAccFileStationForceDestroyRecycle shows where a forced destroy puts the
// content when the recycle bin is on.
func TestAccFileStationForceDestroyRecycle(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	a, b := acctest.Prefix+token+"-fda", acctest.Prefix+token+"-fdb"
	config := acctest.LiveConfig(sharesConfig(a, b, volume) + `
resource "synology_filestation_folder" "app" {
  path                = "/${synology_share.a.name}/app"
  deletion_protection = false
  force_destroy       = true
}
`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					if _, err := dsmfilestation.Upload(ctx, c, "/"+a+"/app/x/y/deep.txt", []byte("deep"), false, true); err != nil {
						t.Fatalf("upload: %v", err)
					}
				},
				// Only the folder goes; the shared folder stays to look into.
				Config: acctest.LiveConfig(sharesConfig(a, b, volume)),
				Check: resource.ComposeAggregateTestCheckFunc(
					dsmMissing(c, "/"+a+"/app"),
					dsmBytes(c, "/"+a+"/#recycle/app/x/y/deep.txt", []byte("deep")),
				),
			},
		},
	})
}

// TestAccFileStationPath reads a file and a folder of known content.
func TestAccFileStationPath(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Shares)
	volume := acctest.ShareVolume(t, c)

	a, b := acctest.Prefix+token+"-pa", acctest.Prefix+token+"-pb"
	data := randomBytes(t, 1000)
	ds := "data.synology_filestation_path"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config: acctest.LiveConfig(sharesConfig(a, b, volume) + fmt.Sprintf(`
resource "synology_filestation_file" "f" {
  path           = "/${synology_share.a.name}/d/sub/f.bin"
  content_base64 = %q
  create_parents = true
}

resource "synology_filestation_file" "g" {
  path    = "/${synology_share.a.name}/d/g.txt"
  content = "hello\n"
  depends_on = [synology_filestation_file.f]
}

data "synology_filestation_path" "file" {
  path                = synology_filestation_file.f.path
  compute_md5         = true
  compute_folder_size = true
  check_writable      = true
}

data "synology_filestation_path" "folder" {
  path                = "/${synology_share.a.name}/d"
  compute_folder_size = true
  check_writable      = true
  depends_on          = [synology_filestation_file.g]
}

data "synology_filestation_path" "missing" {
  path       = "/${synology_share.a.name}/nope"
  depends_on = [synology_filestation_file.g]
}
`, base64.StdEncoding.EncodeToString(data))),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds+".file", "exists", "true"),
				resource.TestCheckResourceAttr(ds+".file", "md5", md5Of(data)),
				resource.TestCheckResourceAttr(ds+".file", "size", "1000"),
				resource.TestCheckResourceAttr(ds+".file", "folder_size", "1000"),
				resource.TestCheckResourceAttr(ds+".file", "file_count", "1"),
				resource.TestCheckResourceAttr(ds+".file", "folder_count", "0"),
				resource.TestCheckResourceAttr(ds+".file", "writable", "true"),
				resource.TestCheckResourceAttr(ds+".file", "real_path", volume+"/"+a+"/d/sub/f.bin"),
				resource.TestCheckResourceAttrSet(ds+".file", "owner"),
				resource.TestCheckResourceAttrSet(ds+".file", "posix_mode"),
				resource.TestCheckResourceAttrSet(ds+".file", "modified_time"),
				resource.TestCheckResourceAttr(ds+".folder", "is_dir", "true"),
				resource.TestCheckResourceAttr(ds+".folder", "folder_size", fmt.Sprint(len(data)+6)),
				resource.TestCheckResourceAttr(ds+".folder", "file_count", "2"),
				resource.TestCheckResourceAttr(ds+".folder", "folder_count", "1"),
				resource.TestCheckResourceAttr(ds+".folder", "writable", "true"),
				resource.TestCheckResourceAttr(ds+".missing", "exists", "false"),
				func(*terraform.State) error {
					// The writability check left nothing behind.
					n, err := dsmfilestation.Count(context.Background(), c, "/"+a+"/d")
					if err != nil || n != 2 {
						return fmt.Errorf("the folder holds %d entries (%v), want 2", n, err)
					}

					return nil
				},
			),
		}},
	})
}

// TestAccFileStationCloudInitMount builds a seed image, mounts it, and reads
// the files back through the mount: the image is proven by DSM's own ISO
// reader. A forced destroy of a folder holding the mount is refused.
func TestAccFileStationCloudInitMount(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ISOMounts, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	a, b := acctest.Prefix+token+"-cia", acctest.Prefix+token+"-cib"
	userData := "#cloud-config\nhostname: tfacc-" + token + "\n"
	network := "version: 2\nethernets: {}\n"
	blob := randomBytes(t, 5000)

	config := func(auto, other bool) string {
		extra := ""
		if other {
			extra = `
resource "synology_filestation_folder" "other" {
  path                = "/${synology_share.a.name}/other"
  deletion_protection = false
  force_destroy       = true
}
`
		}

		return acctest.LiveConfig(sharesConfig(a, b, volume) + extra + fmt.Sprintf(`
resource "synology_filestation_folder" "vm" {
  path                = "/${synology_share.a.name}/vm"
  deletion_protection = false
}

resource "synology_filestation_cloud_init" "seed" {
  path           = "${synology_filestation_folder.vm.path}/seed.iso"
  user_data      = %q
  meta_data      = "instance-id: tfacc"
  network_config = %q
}

resource "synology_filestation_folder" "mnt" {
  path                = "${synology_filestation_folder.vm.path}/mnt"
  deletion_protection = false
}

resource "synology_filestation_iso_mount" "seed" {
  source      = synology_filestation_cloud_init.seed.path
  mount_point = synology_filestation_folder.mnt.path
  auto_mount  = %v
}

resource "synology_filestation_iso" "data" {
  path         = "${synology_filestation_folder.vm.path}/data.iso"
  volume_label = "Data_1"
  files        = { "Sub Dir/Mixed Case ü.txt" = "text" }
  files_base64 = { "bin/blob" = %q }
}

resource "synology_filestation_folder" "data" {
  path                = "${synology_filestation_folder.vm.path}/data"
  deletion_protection = false
}

resource "synology_filestation_iso_mount" "data" {
  source      = synology_filestation_iso.data.path
  mount_point = synology_filestation_folder.data.path
}
`, userData, network, auto, base64.StdEncoding.EncodeToString(blob)))
	}

	mnt := "/" + a + "/vm/mnt"

	listsFiles := func(*terraform.State) error {
		for name, want := range map[string]string{"user-data": userData, "meta-data": "instance-id: tfacc", "network-config": network} {
			got, err := dsmfilestation.Download(ctx, c, mnt+"/"+name)
			if err != nil {
				return fmt.Errorf("downloading %s from the mount: %w", name, err)
			}

			if string(got) != want {
				return fmt.Errorf("%s in the mount holds %q, want %q", name, got, want)
			}
		}

		e, _, err := dsmfilestation.Stat(ctx, c, mnt)
		if err != nil || e.MountPointType == nil || *e.MountPointType != "iso" {
			return fmt.Errorf("the mount point reads %+v, %v", e, err)
		}

		// The general image keeps names exactly (Joliet) and binary
		// content.
		for p, want := range map[string][]byte{"/Sub Dir/Mixed Case ü.txt": []byte("text"), "/bin/blob": blob} {
			got, err := dsmfilestation.Download(ctx, c, "/"+a+"/vm/data"+p)
			if err != nil || md5Of(got) != md5Of(want) {
				return fmt.Errorf("%s in the data image: %d bytes, %v", p, len(got), err)
			}
		}

		return nil
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config(false, true),
				Check: resource.ComposeAggregateTestCheckFunc(
					listsFiles,
					resource.TestCheckResourceAttr("synology_filestation_iso_mount.seed", "real_path", volume+mnt),
					func(s *terraform.State) error {
						// DSM's digest of the image equals the one built.
						sum, err := dsmfilestation.MD5(ctx, c, "/"+a+"/vm/seed.iso", taskWait)
						if want := s.RootModule().Resources["synology_filestation_cloud_init.seed"].Primary.Attributes["md5"]; err != nil || sum != want {
							return fmt.Errorf("DSM's MD5 %s (%v), state %s", sum, err, want)
						}

						return nil
					},
				),
			},
			{Config: config(false, true), PlanOnly: true},
			{
				Config: config(true, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("synology_filestation_iso_mount.seed", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(listsFiles, resource.TestCheckResourceAttr("synology_filestation_iso_mount.seed", "auto_mount", "true")),
			},
			{
				ResourceName:      "synology_filestation_iso_mount.seed",
				ImportState:       true,
				ImportStateId:     mnt,
				ImportStateVerify: true,
			},
			{
				// A folder holding a mount is never deleted recursively, even
				// with force_destroy.
				PreConfig: func() {
					if err := dsmfilestation.CreateFolder(ctx, c, "/"+a+"/other/m2", false); err != nil {
						t.Fatalf("create folder: %v", err)
					}

					if err := dsmfilestation.MountISO(ctx, c, "/"+a+"/vm/seed.iso", "/"+a+"/other/m2", false); err != nil {
						t.Fatalf("mount: %v", err)
					}
				},
				Config:      config(true, false),
				ExpectError: regexp.MustCompile(`Folder holds a mount point`),
			},
			{
				PreConfig: func() {
					if err := dsmfilestation.Unmount(ctx, c, "/"+a+"/other/m2"); err != nil {
						t.Fatalf("unmount: %v", err)
					}
				},
				Config: config(true, false),
				Check:  dsmMissing(c, "/"+a+"/other"),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			mounts, err := dsmfilestation.ListMounts(ctx, c)
			if err != nil {
				return err
			}

			for _, m := range mounts.ISO {
				if strings.Contains(m.MountPoint, token) {
					return fmt.Errorf("the mount on %s is still listed", m.MountPoint)
				}
			}

			return nil
		},
	})
}

// TestAccFileStationSharingLink: a protected link, its URL ending in its id,
// then account protection, expiry and an access limit, an import by path, no
// protection at all, on this link and on a new one, and a destroy that removes
// both.
func TestAccFileStationSharingLink(t *testing.T) {
	c, token := acctest.Setup(t, acctest.SharingLinks, acctest.Shares)
	volume := acctest.ShareVolume(t, c)
	ctx := context.Background()

	a, b := acctest.Prefix+token+"-sla", acctest.Prefix+token+"-slb"
	name := "synology_filestation_sharing_link.docs"

	config := func(body string) string {
		return acctest.LiveConfig(sharesConfig(a, b, volume) + `
resource "synology_filestation_folder" "docs" {
  path                = "/${synology_share.a.name}/docs"
  deletion_protection = false
}

resource "synology_filestation_sharing_link" "docs" {
  path = synology_filestation_folder.docs.path
` + body + `
}
`)
	}

	var id string

	public := func(l dsmfilestation.Link) error {
		if l.Protect == nil || *l.Protect != dsmfilestation.ProtectNone {
			return fmt.Errorf("DSM's link is protected, want it public")
		}

		return nil
	}

	dsmLink := func(check func(dsmfilestation.Link) error) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id = s.RootModule().Resources[name].Primary.Attributes["id"]

			l, found, err := dsmfilestation.FindLink(ctx, c, id)
			if err != nil || !found {
				return fmt.Errorf("DSM's link: found %v, %v", found, err)
			}

			return check(l)
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: config("  password_wo = \"tfacc-Pw-" + token + "\"\n  password_wo_version = 1\n  expires_at = \"2031-01-02 03:04:05\"\n  access_limit = 5"),
				Check: dsmLink(func(l dsmfilestation.Link) error {
					if l.URL == nil || !strings.HasSuffix(*l.URL, "/"+l.ID) || l.HasPassword == nil || !*l.HasPassword ||
						l.DateExpired == nil || *l.DateExpired != "2031-01-02 03:04:05" || l.ExpireTimes == nil || *l.ExpireTimes != 5 {
						return fmt.Errorf("DSM's link differs from the configuration")
					}

					return nil
				}),
			},
			{
				Config: config(fmt.Sprintf("  allowed_users = [%q]\n  allowed_groups = [\"administrators\"]", os.Getenv(provider.EnvUsername))),
				Check: dsmLink(func(l dsmfilestation.Link) error {
					if l.Protect == nil || *l.Protect != "user" || len(l.Users) != 1 || len(l.Groups) != 1 || *l.DateExpired != "" || *l.ExpireTimes != 0 {
						return fmt.Errorf("DSM's link is not protected by group alone, or kept its expiry")
					}

					return nil
				}),
			},
			{
				ResourceName:      name,
				ImportState:       true,
				ImportStateId:     "/" + a + "/docs",
				ImportStateVerify: true,
			},
			{
				Config: config("  password_wo = \"tfacc-Pw2-" + token + "\"\n  password_wo_version = 2\n  available_from = \"2030-01-01 00:00:00\""),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "status", "inactive"),
					dsmLink(func(l dsmfilestation.Link) error {
						if l.Protect == nil || *l.Protect != "password" || l.HasPassword == nil || !*l.HasPassword {
							return fmt.Errorf("DSM's link is not password-protected")
						}

						return nil
					}),
				),
			},
			{
				// No protection set: this link becomes public, and the new one is
				// made public.
				Config: config("") + `
resource "synology_filestation_folder" "open" {
  path                = "/${synology_share.b.name}/open"
  deletion_protection = false
}

resource "synology_filestation_sharing_link" "open" {
  path = synology_filestation_folder.open.path
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(name, "public", "true"),
					dsmLink(public),
					resource.TestCheckResourceAttr("synology_filestation_sharing_link.open", "public", "true"),
					func(s *terraform.State) error {
						l, found, err := dsmfilestation.FindLink(ctx, c, s.RootModule().Resources["synology_filestation_sharing_link.open"].Primary.ID)
						if err != nil || !found {
							return fmt.Errorf("DSM's new link: found %v, %v", found, err)
						}

						return public(l)
					},
				),
			},
		},
		CheckDestroy: func(*terraform.State) error {
			links, err := dsmfilestation.ListLinks(ctx, c)
			if err != nil {
				return err
			}

			for _, l := range links {
				if l.ID == id || strings.HasPrefix(l.Path, "/"+a+"/") || strings.HasPrefix(l.Path, "/"+b+"/") {
					return fmt.Errorf("the link to %s is still there", l.Path)
				}
			}

			return nil
		},
	})
}

// taskWait bounds a DSM task a check starts.
const taskWait = 2 * time.Minute
