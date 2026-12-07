package pkgcenter_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const res = "synology_package.test"

func packageConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_package\" \"test\" {\n"+body+"\n}\n")
}

// factories run the provider with the write guard on, and the package
// allow-list naming the packages the tests write.
func factories(f *dsmfake.Fake) map[string]func() (tfprotov6.ProviderServer, error) {
	return acctest.Factories(acctest.FakeEnv(f,
		provider.EnvAccWritePrefix, "tfacc-",
		provider.EnvAccWriteAllow, "package=PDFViewer,DocumentViewer,Contacts,TextEditor,ContainerManager,FileStation,PaidPackage,WizardPackage,EulaPackage,Missing,Node.js_v22,OtherSource,Orphan",
	))
}

func status(f *dsmfake.Fake, id, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, installed := f.PackageStatus(id)

		switch {
		case want == "" && installed:
			return fmt.Errorf("package %s is installed (%s)", id, got)
		case want != "" && got != want:
			return fmt.Errorf("package %s status %q, installed %v; want %q", id, got, installed, want)
		}

		return nil
	}
}

func calls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(apiMethod); got != want {
			return fmt.Errorf("%d calls to %s, want %d", got, apiMethod, want)
		}

		return nil
	}
}

func TestPackageLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		CheckDestroy:             status(f, "PDFViewer", ""),
		Steps: []resource.TestStep{
			{
				// Unset, running follows DSM: the quick install starts it.
				Config: packageConfig(f, `  name = "PDFViewer"
  deletion_protection = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "PDFViewer"),
					resource.TestCheckResourceAttr(res, "display_name", "PDF Viewer"),
					resource.TestCheckResourceAttr(res, "version", "1.3.1-1233"),
					resource.TestCheckResourceAttr(res, "volume", "/volume1"),
					resource.TestCheckResourceAttr(res, "running", "true"),
					resource.TestCheckResourceAttr(res, "status", "running"),
					resource.TestCheckResourceAttr(res, "install_type", ""),
					resource.TestCheckResourceAttr(res, "startable", "true"),
					status(f, "PDFViewer", "running"),
				),
			},
			{
				Config: packageConfig(f, `  name = "PDFViewer"
  running = false
  deletion_protection = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "running", "false"),
					resource.TestCheckResourceAttr(res, "status", "stop"),
					status(f, "PDFViewer", "stop"),
				),
			},
			{
				// Started outside Terraform: the plan stops it again.
				PreConfig: func() { f.SetPackageStatus("PDFViewer", "running") },
				Config: packageConfig(f, `  name = "PDFViewer"
  running = false
  deletion_protection = false`),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate)}},
				Check:            status(f, "PDFViewer", "stop"),
			},
			{
				Config: packageConfig(f, `  name = "PDFViewer"
  running = true
  deletion_protection = false`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "status", "running"),
					status(f, "PDFViewer", "running"),
				),
			},
			{
				ResourceName:                         res,
				ImportState:                          true,
				ImportStateId:                        "PDFViewer",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "name",
				ImportStateVerifyIgnore:              []string{"deletion_protection", "timeouts"},
			},
			{
				// An imported package is protected, so this import runs
				// with the default.
				Config:          packageConfig(f, `  name = "PDFViewer"`),
				ResourceName:    res,
				ImportState:     true,
				ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: packageConfig(f, `  name = "PDFViewer"
  deletion_protection = false`),
			},
		},
	})
}

func TestPackageImportIsProtected(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{
				Config: packageConfig(f, `  name = "TextEditor"`) + `
import {
  to = synology_package.test
  id = "TextEditor"
}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "deletion_protection", "true"),
					resource.TestCheckResourceAttr(res, "running", "true"),
					resource.TestCheckResourceAttr(res, "volume", "/volume1"),
					calls(f, "SYNO.Core.Package.Installation.install", 0),
				),
			},
			{
				Config:      packageConfig(f, `  name = "TextEditor"`),
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				// Left for the framework's destroy.
				Config: packageConfig(f, `  name = "TextEditor"
  deletion_protection = false`),
			},
		},
	})
}

func TestPackageCreateRefusals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, setup, want string
	}{
		{"installed", "", `Package is already installed[\s\S]*import`},
		{"Missing", "", `Package is not in the catalogue`},
		{"PaidPackage", "", `Paid packages are not installed`},
		{"WizardPackage", "", `Package needs the installation wizard`},
		{"EulaPackage", "", `Package has a licence agreement`},
		{"Contacts", "", `Package needs other packages[\s\S]*Node\.js_v22, SynologyApplicationService`},
		{"DocumentViewer", "PDFViewer", `Package conflicts with an installed package[\s\S]*PDFViewer`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.setup != "" {
				f.InstallPackage(tc.setup, "running")
			}

			name := tc.name
			if name == "installed" {
				name = "TextEditor"
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				Steps: []resource.TestStep{{
					Config:      packageConfig(f, fmt.Sprintf("  name = %q\n", name)),
					ExpectError: regexp.MustCompile(tc.want),
					Check:       calls(f, "SYNO.Core.Package.Installation.install", 0),
				}},
			})

			if got := f.Calls("SYNO.Core.Package.Installation.install"); got != 0 {
				t.Errorf("%d installs sent", got)
			}
		})
	}
}

func TestPackageInstallFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		prep func(f *dsmfake.Fake)
		want string
	}{
		{"refused", func(f *dsmfake.Fake) { f.RefuseInstall("PDFViewer", dsmpkgcenter.CodeNoVolume) }, `DSM error 4502`},
		{"task failed", func(f *dsmfake.Fake) { f.FailInstall("PDFViewer", 4540) }, `DSM could not install package "PDFViewer": DSM error[\s]+4540`},
		{"not feasible", func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.Package.feasibility_check", dsmpkgcenter.CodeNotFeasible) }, `feasibility check refused[\s]+to[\s]+install`},
		{"wrong volume", nil, `Volume cannot hold packages`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.prep != nil {
				tc.prep(f)
			}

			volume := ""
			if tc.prep == nil {
				volume = "  volume = \"/volume2\"\n"
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				Steps: []resource.TestStep{{
					Config:      packageConfig(f, "  name = \"PDFViewer\"\n"+volume),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if _, installed := f.PackageStatus("PDFViewer"); installed {
				t.Error("the package is installed after a failed create")
			}
		})
	}
}

func TestPackageInstallReplyLost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailAfterOnce("SYNO.Core.Package.Installation.install", 100)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: packageConfig(f, `  name = "PDFViewer"
  deletion_protection = false`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(res, "status", "running"),
				calls(f, "SYNO.Core.Package.Installation.install", 1),
			),
		}},
	})
}

func TestPackageInstallStopped(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: packageConfig(f, `  name = "PDFViewer"
  running = false
  deletion_protection = false`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(res, "status", "stop"),
				status(f, "PDFViewer", "stop"),
				calls(f, "SYNO.Core.Package.Control.stop", 0),
			),
		}},
	})
}

func TestPackageRemovedOutsideIsInstalledAgain(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := packageConfig(f, `  name = "PDFViewer"
  deletion_protection = false`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:          func() { f.RemovePackage("PDFViewer") },
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
			{
				Config: config,
				Check:  resource.ComposeAggregateTestCheckFunc(status(f, "PDFViewer", "running"), calls(f, "SYNO.Core.Package.Installation.install", 2)),
			},
		},
	})
}

func TestPackageSystemAndWizardRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	system := `resource "synology_package" "fs" {
  name                = "FileStation"
  deletion_protection = false
}
`
	importFS := "import {\n  to = synology_package.fs\n  id = \"FileStation\"\n}\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, system+importFS),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_package.fs", "install_type", "system"),
					resource.TestCheckResourceAttr("synology_package.fs", "startable", "false"),
					resource.TestCheckNoResourceAttr("synology_package.fs", "volume"),
				),
			},
			{
				// A package that cannot be stopped refuses running = false
				// at plan time.
				Config: acctest.FakeConfig(f, `resource "synology_package" "fs" {
  name                = "FileStation"
  running             = false
  deletion_protection = false
}
`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Package cannot be started or stopped`),
			},
			{
				Config:      acctest.FakeConfig(f, system),
				Destroy:     true,
				ExpectError: regexp.MustCompile(`System packages are not uninstalled`),
			},
			{
				// Forget it without uninstalling.
				Config: acctest.FakeConfig(f, "removed {\n  from = synology_package.fs\n  lifecycle {\n    destroy = false\n  }\n}\n"),
				Check:  status(f, "FileStation", "running"),
			},
		},
	})
}

func TestPackageUninstallWizardAndDependents(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.InstallPackage("DocumentViewer", "running")

	cm := `resource "synology_package" "cm" {
  name                = "ContainerManager"
  deletion_protection = false
%s}
`
	importCM := "import {\n  to = synology_package.cm\n  id = \"ContainerManager\"\n}\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, fmt.Sprintf(cm, "")+importCM)},
			{
				// Stopping it would stop Document Viewer, which needs it.
				Config:      acctest.FakeConfig(f, fmt.Sprintf(cm, "  running = false\n")),
				ExpectError: regexp.MustCompile(`would change other packages[\s\S]*DocumentViewer`),
				Check:       status(f, "ContainerManager", "running"),
			},
			{
				Config:      acctest.FakeConfig(f, fmt.Sprintf(cm, "")),
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Package has an uninstall wizard`),
			},
			{
				Config: acctest.FakeConfig(f, "removed {\n  from = synology_package.cm\n  lifecycle {\n    destroy = false\n  }\n}\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(status(f, "ContainerManager", "running"), calls(f, "SYNO.Core.Package.Control.stop", 0)),
			},
		},
	})
}

func TestPackageDependentsBlockUninstall(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := packageConfig(f, `  name = "PDFViewer"
  deletion_protection = false`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: config},
			{
				// Another package now depends on it.
				PreConfig:   func() { f.SetPackageDependency("TextEditor", "PDFViewer") },
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`would change other packages[\s\S]*TextEditor`),
			},
			{
				PreConfig: func() { f.SetPackageDependency("TextEditor") },
				Config:    config,
				Destroy:   true,
				Check:     status(f, "PDFViewer", ""),
			},
		},
	})
}

func TestPackageMoveIsRefused(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, `  name = "PDFViewer"
  volume = "/volume1"
  deletion_protection = false`)},
			{
				Config: packageConfig(f, `  name = "PDFViewer"
  volume = "/volume2"
  deletion_protection = false`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Moving a package is not supported`),
			},
		},
	})
}

func TestPackageWritesNeedTheAllowList(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, provider.EnvAccWritePrefix, "tfacc-")),
		Steps: []resource.TestStep{{
			Config:      packageConfig(f, `  name = "PDFViewer"`),
			ExpectError: regexp.MustCompile(`write guard: "PDFViewer" is not in the[\s]+write[\s]+allow-list[\s]+for[\s]+"package"`),
		}},
	})

	if got := f.Calls("SYNO.Core.Package.Installation.install"); got != 0 {
		t.Errorf("%d installs reached DSM", got)
	}
}
