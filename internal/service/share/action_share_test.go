package share_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// actionConfig triggers the action after a terraform_data resource is
// created, as a configuration runs an action.
func actionConfig(action, body string) string {
	return fmt.Sprintf(`
action %q "this" {
  config {
%s
  }
}

resource "terraform_data" "trigger" {
  input = "run"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.%s.this]
    }
  }
}
`, action, body, action)
}

var actionVersions = []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)}

func TestShareRecycleBinEmptyAction(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}, {"name": "other", "vol_path": "/volume1", "uuid": "c3d4"}}
	f.AddFolder("/media/#recycle")
	f.AddFile("/media/#recycle/old.txt", []byte("old"))
	f.AddFolder("/other/#recycle")
	f.AddFile("/other/#recycle/kept.txt", []byte("kept"))
	f.RecycleBinCleaning(1)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_recycle_bin_empty", `    share = "media"`)),
		}},
	})

	if got := f.RecycleBinStarts(); !slices.Equal(got, []string{"media"}) {
		t.Errorf("recycle bins emptied: %v, want [media]", got)
	}

	if f.PathExists("/media/#recycle/old.txt") || !f.PathExists("/other/#recycle/kept.txt") {
		t.Error("the action emptied the wrong recycle bin")
	}

	if f.Calls("SYNO.Core.RecycleBin.get") < 2 {
		t.Error("the action did not wait for DSM to finish")
	}
}

func TestShareRecycleBinEmptyActionRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ share, want string }{
		{"nothere", `No such shared folder`},
		{"", `Missing shared folder`},
	} {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				TerraformVersionChecks:   actionVersions,
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, actionConfig("synology_share_recycle_bin_empty", fmt.Sprintf(`    share = %q`, c.share))),
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if n := f.Calls("SYNO.Core.RecycleBin.start"); n != 0 {
				t.Errorf("start sent %d times for a refused shared folder", n)
			}
		})
	}
}

// A cleanup DSM still reports when the wait ends fails the action.
func TestShareRecycleBinEmptyActionTimesOut(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.RecycleBinCleaning(1000)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      acctest.FakeConfig(f, actionConfig("synology_share_recycle_bin_empty", `    share = "media"`)),
			ExpectError: regexp.MustCompile(`DSM is still emptying the recycle bin`),
		}},
	})

	if got := f.RecycleBinStarts(); !slices.Equal(got, []string{"media"}) {
		t.Errorf("recycle bins emptied: %v, want [media] once", got)
	}
}

func TestSharePermissionReportAction(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}, {"name": "reports", "vol_path": "/volume2", "uuid": "c3d4"}}
	f.AddFolder("/reports/2026")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media", "reports"]
    save_path = "/reports/2026"`)),
		}},
	})

	if got := f.PermissionReports(); !slices.Equal(got, []string{"/volume1/media/*,/volume2/reports/*:true"}) {
		t.Errorf("reports: %v; want both shared folders' whole trees, and the task stopped", got)
	}

	if !f.PathExists("/reports/2026/Synology_PermissionReport_0001.csv") {
		t.Error("the report was not written")
	}
}

// A report DSM cannot write, here into a folder it does not have, fails the
// action, and its task is ended.
func TestSharePermissionReportActionFailure(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media"]
    save_path = "/media/none"`)),
			ExpectError: regexp.MustCompile(`DSM could not write the permission report`),
		}},
	})

	if got := f.PermissionReports(); !slices.Equal(got, []string{"/volume1/media/*:true"}) {
		t.Errorf("reports: %v; want the failed task stopped", got)
	}
}

// A status DSM's own dialog stops polling at, other than initializing,
// scanning and success, ends the wait at once and fails the action.
func TestSharePermissionReportActionEndedWithoutSuccess(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.AddFolder("/media/reports")
	f.ReportStatusOnce("cancelled")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media"]
    save_path = "/media/reports"`)),
			ExpectError: regexp.MustCompile(`DSM ended the report task without reporting success`),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.PermissionReport.export_status"); n != 1 {
		t.Errorf("%d status reads; a final status ends the wait", n)
	}
}

// A task DSM reports finished, but neither with success nor with a status
// word, fails the action: only a report DSM says it wrote succeeds.
func TestSharePermissionReportActionFinishedWithoutSuccess(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.AddFolder("/media/reports")
	f.ReportFinishedWithoutSuccess()

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media"]
    save_path = "/media/reports"`)),
			ExpectError: regexp.MustCompile(`DSM ended the report task without reporting success`),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.PermissionReport.export_status"); n != 1 {
		t.Errorf("%d status reads; a finished task ends the wait", n)
	}

	if got := f.PermissionReports(); !slices.Equal(got, []string{"/volume1/media/*:true"}) {
		t.Errorf("reports: %v; want the finished task stopped", got)
	}
}

// Shared folders unknown until apply skip the checks that need them.
func TestSharePermissionReportActionWithUnknownShares(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.AddFolder("/media/reports")

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "x" {
  input = "media"
}

action "synology_share_permission_report" "test" {
  config {
    shares    = [for s in range(length(terraform_data.x.output)) : terraform_data.x.output]
    save_path = "/media/reports"
  }
}

resource "terraform_data" "trigger" {
  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.synology_share_permission_report.test]
    }
  }
}
`),
		}},
	})
}

// A status read that names no status yet, as one before DSM started the
// task may, is not final: the action keeps waiting until the report is
// written.
func TestSharePermissionReportActionWaitsWithoutStatus(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
	f.AddFolder("/media/reports")
	f.ReportStatusless(1)

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   actionVersions,
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media"]
    save_path = "/media/reports"`)),
		}},
	})

	if n := f.Calls("SYNO.Core.Share.PermissionReport.export_status"); n != 2 {
		t.Errorf("%d status reads, want 2: one without a status, one that reports the report written", n)
	}
}

// A report that does not end within the wait fails the action, which stops the
// task, or says that it could not; a status DSM does not answer is reported as
// such, and the task is stopped too.
func TestSharePermissionReportActionInterrupted(t *testing.T) {
	t.Parallel()

	const (
		status = "SYNO.Core.Share.PermissionReport.export_status"
		stop   = "SYNO.Core.Share.PermissionReport.export_stop"
	)

	for name, c := range map[string]struct {
		inject  func(*dsmfake.Fake)
		want    string
		stopped bool
	}{
		"timeout": {
			inject:  func(f *dsmfake.Fake) { f.ReportStatusless(1000) },
			want:    `(?s)DSM did not finish the permission report.*so\s+the\s+provider\s+stopped\s+it`,
			stopped: true,
		},
		"timeout and failed stop": {
			inject: func(f *dsmfake.Fake) { f.ReportStatusless(1000); f.FailOnce(stop, 105) },
			want:   `(?s)DSM did not finish the permission report.*the\s+provider\s+could\s+not\s+stop\s+it`,
		},
		"failed status read": {
			inject:  func(f *dsmfake.Fake) { f.FailOnce(status, 105) },
			want:    `Reading the state of DSM's permission report`,
			stopped: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}
			f.AddFolder("/media/reports")
			c.inject(f)

			resource.UnitTest(t, resource.TestCase{
				TerraformVersionChecks:   actionVersions,
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config: acctest.FakeConfig(f, actionConfig("synology_share_permission_report", `
    shares    = ["media"]
    save_path = "/media/reports"`)),
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if got, want := f.PermissionReports(), fmt.Sprintf("/volume1/media/*:%t", c.stopped); !slices.Equal(got, []string{want}) {
				t.Errorf("reports: %v, want [%s]", got, want)
			}
		})
	}
}

func TestSharePermissionReportActionRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []struct{ body, want string }{
		{`shares = ["media"]
    save_path = "media/x"`, `Invalid save path`},
		{`shares = []
    save_path = "/media"`, `No shared folders`},
		{`shares = ["a/b"]
    save_path = "/media"`, `Invalid shared folder name`},
		{`shares = ["nothere"]
    save_path = "/media"`, `DSM\s+lists\s+no\s+shared\s+folder\s+named\s+"nothere"`},
		{`shares = ["media"]
    save_path = "/nothere/x"`, `save_path\s+names\s+shared\s+folder\s+"nothere"`},
	} {
		t.Run(c.body, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.Shares = []map[string]any{{"name": "media", "vol_path": "/volume1", "uuid": "a1b2"}}

			resource.UnitTest(t, resource.TestCase{
				TerraformVersionChecks:   actionVersions,
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      acctest.FakeConfig(f, actionConfig("synology_share_permission_report", "    "+strings.TrimSpace(c.body))),
					ExpectError: regexp.MustCompile(c.want),
				}},
			})

			if n := f.Calls("SYNO.Core.Share.PermissionReport.export"); n != 0 {
				t.Errorf("export sent %d times for a refused report", n)
			}
		})
	}
}
