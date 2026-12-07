package pkgcenter_test

import (
	"context"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const unprotected = `  name = "PDFViewer"
  deletion_protection = false
`

func TestPackageCreateEnvironment(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, body string
		prep       func(*dsmfake.Fake)
		want       string
	}{
		{"busy", unprotected, func(f *dsmfake.Fake) { f.SetPackageCenterBusy(true) }, `Package Center is busy`},
		{"several volumes", unprotected, func(f *dsmfake.Fake) { f.AddPackageVolume("/volume2") }, `Choose a volume[\s\S]*/volume1, /volume2`},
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
				ExpectError: regexp.MustCompile(`DSM does not list package "PDFViewer"`),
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
		}, `feasibility check refused[\s]+to[\s]+stop`},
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
		}, `feasibility check refused[\s]+to[\s]+uninstall`},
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

// changeAfterPlan changes DSM between the plan and the apply.
type changeAfterPlan func()

func (c changeAfterPlan) CheckPlan(context.Context, plancheck.CheckPlanRequest, *plancheck.CheckPlanResponse) {
	c()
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
					changeAfterPlan(func() { f.SetPackageStatus("PDFViewer", "stop") }),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					status(f, "PDFViewer", "stop"),
					calls(f, "SYNO.Core.Package.Control.start", 0),
				),
			},
		},
	})
}
