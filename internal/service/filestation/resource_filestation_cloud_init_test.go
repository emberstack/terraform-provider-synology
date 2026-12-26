package filestation_test

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/iso"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func cloudInitConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_filestation_cloud_init\" \"test\" {\n"+body+"\n}\n")
}

func seedImage(t *testing.T, userData, metaData string) []byte {
	t.Helper()

	img, err := iso.Build("cidata", []iso.File{{Path: "user-data", Data: []byte(userData)}, {Path: "meta-data", Data: []byte(metaData)}})
	if err != nil {
		t.Fatal(err)
	}

	return img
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

// A value known only at apply can still turn out null, so it conflicts with
// nothing at plan. created_time of a folder is such a value.
func TestFileStationCloudInitUnknownUserData(t *testing.T) {
	t.Parallel()

	const folder = `
resource "synology_filestation_folder" "x" {
  path                = "/tfacc-s/x"
  deletion_protection = false
}
`

	for _, tc := range []struct{ name, body, want string }{
		{
			"write-only wins", `
  user_data            = synology_filestation_folder.x.created_time == "" ? "plain" : null
  user_data_wo         = "secret"
  user_data_wo_version = 1`, "secret",
		},
		{
			"plain wins", `
  user_data            = "plain"
  user_data_wo         = synology_filestation_folder.x.created_time == "" ? "secret" : null
  user_data_wo_version = synology_filestation_folder.x.created_time == "" ? 1 : null`, "plain",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fileStationFake(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: cloudInitConfig(f, "  path = \"/tfacc-s/seed.iso\""+tc.body) + folder,
					Check:  holdsImage(f, "/tfacc-s/seed.iso", seedImage(t, tc.want, "")),
				}},
			})
		})
	}
}
