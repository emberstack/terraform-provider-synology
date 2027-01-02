package pkgcenter_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const res = "synology_package.test"

const unprotected = `  name = "PDFViewer"
  deletion_protection = false
`

func packageConfig(f *dsmfake.Fake, body string) string {
	return acctest.FakeConfig(f, "\nresource \"synology_package\" \"test\" {\n"+body+"\n}\n")
}

// factories run the provider with the write guard on, and the package
// allow-list naming the packages the tests write.
func factories(f *dsmfake.Fake) map[string]func() (tfprotov6.ProviderServer, error) {
	return acctest.Factories(acctest.FakeEnv(f,
		provider.EnvAccWritePrefix, "tfacc-",
		provider.EnvAccWriteAllow, "package=PDFViewer,DocumentViewer,Contacts,TextEditor,ContainerManager,FileStation,PaidPackage,WizardPackage,Missing,Node.js_v22,OtherSource,Orphan,SystemPackage",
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
		{"not feasible", func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.Package.feasibility_check", dsmpkgcenter.CodeNotFeasible) }, `feasibility check refused[\s]+to[\s]+install[\s\S]*4556`},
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

func TestPackageNotStartableAndNotUninstallable(t *testing.T) {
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
				ExpectError: regexp.MustCompile(`DSM does not let the package be uninstalled`),
			},
			{
				// Forget it without uninstalling.
				Config: acctest.FakeConfig(f, "removed {\n  from = synology_package.fs\n  lifecycle {\n    destroy = false\n  }\n}\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(status(f, "FileStation", "running"), calls(f, "SYNO.Core.Package.Uninstallation.uninstall", 0)),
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

func TestPackageVolumeOfAPackageWithoutOne(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: packageConfig(f, `  name = "FileStation"
  volume = "/volume1"`) + `
import {
  to = synology_package.test
  id = "FileStation"
}
`,
			ExpectError: regexp.MustCompile(`on\s+no\s+volume[\s\S]*leave\s+volume\s+unset`),
		}},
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

func TestPackageCreateEnvironment(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, body string
		prep       func(*dsmfake.Fake)
		want       string
	}{
		{"busy", unprotected, func(f *dsmfake.Fake) { f.SetPackageCenterBusy(true) }, `Package Center is busy`},
		{"several volumes", unprotected, func(f *dsmfake.Fake) { f.AddPackageVolume("/volume2") }, `Choose a volume[\s\S]*/volume1, /volume2`},
		{
			"volume of a system package", "  name = \"SystemPackage\"\n  volume = \"/volume1\"\n", func(f *dsmfake.Fake) { f.AddPackageVolume("/volume2") },
			`Package takes no volume[\s\S]*on\s+no\s+volume[\s\S]*leave\s+volume\s+unset`,
		},
		{"other source", "  name = \"OtherSource\"\n", nil, `Package is not from Synology`},
		{"missing dependency", "  name = \"Orphan\"\n", nil, `DSM cannot install the package[\s\S]*Withdrawn`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.prep != nil {
				tc.prep(f)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				Steps: []resource.TestStep{{
					Config:      packageConfig(f, tc.body),
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})

			if got := f.Calls("SYNO.Core.Package.Installation.install"); got != 0 {
				t.Errorf("%d installs sent", got)
			}
		})
	}
}

func TestPackageChosenVolume(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddPackageVolume("/volume2")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: packageConfig(f, unprotected+"  volume = \"/volume2\"\n"),
			Check:  resource.TestCheckResourceAttr(res, "volume", "/volume2"),
		}},
	})
}

// DSM installs a system package with DSM itself, whatever volume it is sent,
// and Package Center asks none for it. On a DSM with several volumes one
// installs with volume unset, state shows it on no volume as DSM lists it, and
// the next plan is empty; also when the wait ends before the install does.
func TestPackageSystemPackageOnSeveralVolumes(t *testing.T) {
	t.Parallel()

	const body = `  name = "SystemPackage"
  deletion_protection = false
`

	for _, tc := range []struct {
		name   string
		hold   int
		status string
	}{
		{"installed", 0, "running"},
		{"still installing", 1000, "installing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.AddPackageVolume("/volume2")
			f.HoldInstall("SystemPackage", tc.hold)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				CheckDestroy:             status(f, "SystemPackage", ""),
				Steps: []resource.TestStep{
					{
						Config: packageConfig(f, body),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(res, "install_type", "system"),
							resource.TestCheckResourceAttr(res, "status", tc.status),
							resource.TestCheckNoResourceAttr(res, "volume"),
							status(f, "SystemPackage", tc.status),
							calls(f, "SYNO.Core.Package.Installation.install", 1),
						),
					},
					{
						PreConfig:        func() { f.SetPackageStatus("SystemPackage", "running") },
						Config:           packageConfig(f, body),
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckNoResourceAttr(res, "volume"),
							calls(f, "SYNO.Core.Package.Installation.install", 1),
						),
					},
				},
			})
		})
	}
}

func TestPackageInstallOutcomes(t *testing.T) {
	t.Parallel()

	t.Run("broken", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.BreakInstall("PDFViewer")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{
				{
					Config:      packageConfig(f, unprotected),
					ExpectError: regexp.MustCompile(`DSM package installed, but it cannot run`),
				},
				{
					// Saved as tainted: the next plan replaces it.
					Config:             packageConfig(f, unprotected),
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				},
			},
		})
	})

	t.Run("failed but listed", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailInstallKeep("PDFViewer", 4540)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{{
				Config: packageConfig(f, unprotected),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(res, "status", "running"), status(f, "PDFViewer", "running")),
			}},
		})
	})

	t.Run("reply lost before DSM acted", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailOnce("SYNO.Core.Package.Installation.install", 100)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{{
				Config:      packageConfig(f, unprotected),
				ExpectError: regexp.MustCompile(`DSM\s+did\s+not\s+list\s+package\s+"PDFViewer"[\s\S]*import`),
			}},
		})

		if got := f.Calls("SYNO.Core.Package.Installation.install"); got != 1 {
			t.Errorf("%d installs sent, want 1: a lost install is never sent again", got)
		}
	})

	t.Run("started although asked not to", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.StartAfterInstall("PDFViewer")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{{
				Config: packageConfig(f, unprotected+"  running = false\n"),
				Check:  resource.ComposeAggregateTestCheckFunc(status(f, "PDFViewer", "stop"), calls(f, "SYNO.Core.Package.Control.stop", 1)),
			}},
		})
	})

	t.Run("started although asked not to, and the stop fails", func(t *testing.T) {
		t.Parallel()

		// The install worked, so the failed stop is a warning, not a taint
		// that would uninstall and reinstall the package. The refresh reads
		// it running, and the next apply stops it.
		f := dsmfake.New(t)
		f.StartAfterInstall("PDFViewer")
		f.FailOnce("SYNO.Core.Package.Control.stop", 4581)

		config := packageConfig(f, unprotected+"  running = false\n")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{
				{
					Config:             config,
					ExpectNonEmptyPlan: true,
					Check: resource.ComposeAggregateTestCheckFunc(
						resource.TestCheckResourceAttr(res, "status", "running"),
						status(f, "PDFViewer", "running"),
					),
				},
				{
					Config: config,
					ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate),
					}},
					Check: resource.ComposeAggregateTestCheckFunc(
						status(f, "PDFViewer", "stop"),
						calls(f, "SYNO.Core.Package.Control.stop", 2),
						calls(f, "SYNO.Core.Package.Uninstallation.uninstall", 0),
					),
				},
			},
		})
	})

	t.Run("catalogue unreadable", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.FailOnce("SYNO.Core.Package.Server.list", 4500)

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{{
				Config:      packageConfig(f, unprotected),
				ExpectError: regexp.MustCompile(`Reading Package Center's catalogue[\s\S]*4500`),
			}},
		})
	})

	t.Run("another version", func(t *testing.T) {
		t.Parallel()

		f := dsmfake.New(t)
		f.InstallVersion("PDFViewer", "1.3.2-0001")

		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(f),
			Steps: []resource.TestStep{{
				Config: packageConfig(f, unprotected),
				Check:  resource.TestCheckResourceAttr(res, "version", "1.3.2-0001"),
			}},
		})
	})
}

func TestPackageRunStateFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		prep func(*dsmfake.Fake)
		// want is the error; "" wants success.
		want string
	}{
		{"refused", func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.Package.Control.stop", dsmpkgcenter.CodeStopFailed) }, `Stopping DSM package[\s\S]*4581`},
		{"not feasible", func(f *dsmfake.Fake) {
			f.FailOnce("SYNO.Core.Package.feasibility_check", dsmpkgcenter.CodeNotFeasible)
		}, `feasibility check refused[\s]+to[\s]+stop[\s\S]*4556`},
		// The detail names the state waited for, not a status read before
		// the wait.
		{"ignored", func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.Package.Control.stop") },
			`DSM accepted the change, but did not show it[\s\S]*did\s+not\s+report\s+package\s+"PDFViewer"\s+stopped\s+within\s+the\s+wait`},
		{"reply lost", func(f *dsmfake.Fake) { f.FailAfterOnce("SYNO.Core.Package.Control.stop", 100) }, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			step := resource.TestStep{
				PreConfig: func() { tc.prep(f) },
				Config:    packageConfig(f, unprotected+"  running = false\n"),
				Check:     status(f, "PDFViewer", "stop"),
			}

			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
				step.Check = nil
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				Steps:                    []resource.TestStep{{Config: packageConfig(f, unprotected)}, step},
			})

			if got := f.Calls("SYNO.Core.Package.Control.stop"); tc.name != "not feasible" && got != 1 {
				t.Errorf("%d stops sent, want 1", got)
			}
		})
	}
}

func TestPackageBusyIsWaitedFor(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, unprotected+"  running = false\n")},
			{
				// DSM works on the package and does not finish in time.
				PreConfig:   func() { f.SetPackageStatus("PDFViewer", "upgrading") },
				Config:      packageConfig(f, unprotected+"  running = true\n"),
				ExpectError: regexp.MustCompile(`DSM still reports package "PDFViewer" upgrading`),
			},
			{
				PreConfig: func() { f.SetPackageStatus("PDFViewer", "stop") },
				Config:    packageConfig(f, unprotected+"  running = true\n"),
				Check:     status(f, "PDFViewer", "running"),
			},
		},
	})

	if got := f.Calls("SYNO.Core.Package.Control.start"); got != 1 {
		t.Errorf("%d starts sent, want 1", got)
	}
}

func TestPackageUninstallFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		prep func(*dsmfake.Fake)
		want string
	}{
		{"not uninstallable", func(f *dsmfake.Fake) { f.SetPackageUninstallable("PDFViewer", false) }, `DSM does not let the package be uninstalled`},
		{"not feasible", func(f *dsmfake.Fake) {
			f.FailOnce("SYNO.Core.Package.feasibility_check", dsmpkgcenter.CodeNotFeasible)
		}, `feasibility check refused[\s]+to[\s]+uninstall[\s\S]*4556`},
		{"ignored", func(f *dsmfake.Fake) { f.IgnoreOnce("SYNO.Core.Package.Uninstallation.uninstall") }, `DSM accepted the change, but did not show it`},
		{"refused", func(f *dsmfake.Fake) {
			f.FailOnce("SYNO.Core.Package.Uninstallation.uninstall", dsmpkgcenter.CodeUninstallFailed)
		}, `Uninstalling DSM package[\s\S]*4560`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(f),
				Steps: []resource.TestStep{
					{Config: packageConfig(f, unprotected)},
					{
						PreConfig:   func() { tc.prep(f) },
						Config:      packageConfig(f, unprotected),
						Destroy:     true,
						ExpectError: regexp.MustCompile(tc.want),
					},
					{
						// Left for the framework's destroy.
						PreConfig: func() { f.SetPackageUninstallable("PDFViewer", true) },
						Config:    packageConfig(f, unprotected),
						Check:     status(f, "PDFViewer", "running"),
					},
				},
			})
		})
	}
}

func TestPackageUninstallReplyLost(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		CheckDestroy:             status(f, "PDFViewer", ""),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, unprotected)},
			{
				PreConfig: func() { f.FailAfterOnce("SYNO.Core.Package.Uninstallation.uninstall", 100) },
				Config:    packageConfig(f, unprotected),
				Destroy:   true,
			},
		},
	})

	if got := f.Calls("SYNO.Core.Package.Uninstallation.uninstall"); got != 1 {
		t.Errorf("%d uninstalls sent, want 1", got)
	}
}

func TestPackageImportOfMissingPackage(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config:        packageConfig(f, unprotected),
			ResourceName:  res,
			ImportState:   true,
			ImportStateId: "PDFViewer",
			ExpectError:   regexp.MustCompile(`Cannot import non-existent remote object`),
		}},
	})
}

func TestPackageRenameReplaces(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, unprotected)},
			{
				Config: packageConfig(f, "  name = \"Node.js_v22\"\n  deletion_protection = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(res, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(status(f, "PDFViewer", ""), status(f, "Node.js_v22", "running")),
			},
		},
	})
}

// With running unset, the run state is not managed: an update for another
// attribute leaves a package stopped after the plan as it is, rather than
// sending the run state the plan copied from state.
func TestPackageUnsetRunningNotManaged(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, `  name = "PDFViewer"
  deletion_protection = true`)},
			{
				Config: packageConfig(f, unprotected),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(res, plancheck.ResourceActionUpdate),
					acctest.BetweenPlanAndApply(func() { f.SetPackageStatus("PDFViewer", "stop") }),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					status(f, "PDFViewer", "stop"),
					calls(f, "SYNO.Core.Package.Control.start", 0),
				),
			},
		},
	})
}

// An install DSM is still working on when the wait ends is saved, with a
// warning, and the next refresh reads how it went.
func TestPackageInstallOutlastsTheWait(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.HoldInstall("PDFViewer", 1000)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		CheckDestroy:             status(f, "PDFViewer", ""),
		Steps: []resource.TestStep{
			{
				Config: packageConfig(f, unprotected),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "id", "PDFViewer"),
					resource.TestCheckResourceAttr(res, "volume", "/volume1"),
					resource.TestCheckResourceAttr(res, "status", "installing"),
				),
			},
			{
				PreConfig: func() { f.SetPackageStatus("PDFViewer", "running") },
				Config:    packageConfig(f, unprotected+"  running = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "status", "running"),
					calls(f, "SYNO.Core.Package.Installation.install", 1),
					calls(f, "SYNO.Core.Package.Control.start", 0),
				),
			},
		},
	})
}

// Without the tests' short budget, the timeouts block bounds the wait: a long
// one follows an install to its end, a short one gives up on it.
func TestPackageCreateTimeout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, timeout string
		polls         int
		want          string
	}{
		// Five polls held take the wait to 3.5 s, past the budget of a second the
		// other tests run with.
		{"long enough", "1m", 5, "running"},
		{"too short", "4s", 1000, "installing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.HoldInstall("PDFViewer", tc.polls)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f), provider.WithReadBackBudget(0)),
				Steps: []resource.TestStep{
					{
						Config: packageConfig(f, unprotected+"  timeouts {\n    create = \""+tc.timeout+"\"\n  }"),
						Check:  resource.TestCheckResourceAttr(res, "status", tc.want),
					},
					{
						// Left for the framework's destroy, which waits while
						// the package is busy.
						PreConfig: func() { f.SetPackageStatus("PDFViewer", "running") },
						Config:    packageConfig(f, unprotected),
					},
				},
			})
		})
	}
}

func TestPackageCenterBusyIsWaitedFor(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.OccupyPackageCenter(1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: packageConfig(f, unprotected),
			Check: resource.ComposeAggregateTestCheckFunc(
				status(f, "PDFViewer", "running"),
				calls(f, "SYNO.Core.Package.Installation.check", 2),
			),
		}},
	})
}

// The operation Create waits for may install the very package: it is refused like
// one that was there before.
func TestPackageInstalledWhileWaiting(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.OccupyPackageCenter(1)
	f.InstallPackageOnRead(1, "PDFViewer", "running")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config:      packageConfig(f, unprotected),
			ExpectError: regexp.MustCompile(`Package is already installed[\s\S]*import`),
		}},
	})

	if got := f.Calls("SYNO.Core.Package.Installation.check"); got != 2 {
		t.Errorf("%d install checks, want 2: the package appears while Create waits", got)
	}

	if got := f.Calls("SYNO.Core.Package.Installation.install"); got != 0 {
		t.Errorf("%d installs sent, want 0", got)
	}

	if got, _ := f.PackageStatus("PDFViewer"); got != "running" {
		t.Errorf("the package installed elsewhere has status %q after the refusal, want running", got)
	}
}

// A change of another attribute does not wait for a package DSM works on.
func TestPackageStateOnlyUpdateDoesNotWait(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, `  name = "PDFViewer"`)},
			{
				PreConfig: func() { f.SetPackageStatus("PDFViewer", "upgrading") },
				Config:    packageConfig(f, unprotected),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "deletion_protection", "false"),
					resource.TestCheckResourceAttr(res, "status", "upgrading"),
				),
			},
			{
				// Left for the framework's destroy.
				PreConfig: func() { f.SetPackageStatus("PDFViewer", "running") },
				Config:    packageConfig(f, unprotected),
			},
		},
	})
}

// A package DSM updated between the plan and the apply keeps the version the
// plan promised until the next refresh.
func TestPackageUpgradedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, "  name = \"PDFViewer\"\n  running = true\n")},
			{
				Config: packageConfig(f, unprotected+"  running = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.UpgradePackage("PDFViewer", "1.3.2-0001") }),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "deletion_protection", "false"),
					resource.TestCheckResourceAttr(res, "version", "1.3.1-1233"),
				),
			},
			{
				RefreshState: true,
				Check:        resource.TestCheckResourceAttr(res, "version", "1.3.2-0001"),
			},
		},
	})
}

// running taken from another resource can be unknown when Terraform plans.
func TestPackageRunningUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	config := func(run string) string {
		return packageConfig(f, unprotected+"  running = terraform_data.run.output\n") + `
resource "terraform_data" "run" {
  input = ` + run + `
}
`
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: config("true"), Check: status(f, "PDFViewer", "running")},
			{
				Config: config("false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(res, tfjsonpath.New("running")),
					plancheck.ExpectUnknownValue(res, tfjsonpath.New("status")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(res, "running", "false"),
					resource.TestCheckResourceAttr(res, "status", "stop"),
					status(f, "PDFViewer", "stop"),
				),
			},
		},
	})
}

func TestPackageMissingOnUpdate(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, `  name = "PDFViewer"`)},
			{
				Config: packageConfig(f, unprotected),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.RemovePackage("PDFViewer") }),
				}},
				ExpectError: regexp.MustCompile(`Package is missing on DSM`),
			},
			// The refused update kept the protection in state, and the
			// framework's destroy does not refresh.
			{RefreshState: true, ExpectNonEmptyPlan: true},
		},
	})
}

// A replacement reaches Delete without a destroy plan, so Delete checks the
// protection itself.
func TestPackageProtectedReplacement(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, `  name = "PDFViewer"`)},
			{
				Config:      packageConfig(f, `  name = "Node.js_v22"`),
				ExpectError: regexp.MustCompile(`Deletion protection is on`),
			},
			{
				// Left for the framework's destroy.
				Config: packageConfig(f, unprotected),
				Check: resource.ComposeAggregateTestCheckFunc(
					status(f, "PDFViewer", "running"),
					calls(f, "SYNO.Core.Package.Uninstallation.uninstall", 0),
				),
			},
		},
	})
}

// A package someone else is uninstalling is waited for, and is then gone, which
// is what the destroy wants.
func TestPackageUninstalledElsewhereDuringDestroy(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		CheckDestroy:             status(f, "PDFViewer", ""),
		Steps: []resource.TestStep{
			{Config: packageConfig(f, unprotected)},
			{
				Config:  packageConfig(f, unprotected),
				Destroy: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.UninstallSlowly("PDFViewer", 1) }),
				}},
			},
		},
	})

	if got := f.Calls("SYNO.Core.Package.Uninstallation.uninstall"); got != 0 {
		t.Errorf("%d uninstalls sent, want 0", got)
	}
}
