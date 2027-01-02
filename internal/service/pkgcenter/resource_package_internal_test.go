package pkgcenter

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// A wait lasts as long as the operation's timeout allows, less the margin, so
// raising a timeout above its default raises the wait too.
func TestBudgetFollowsTheTimeout(t *testing.T) {
	t.Parallel()

	budget := func(data *kit.ProviderData, timeout time.Duration) time.Duration {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()

		return (&packageResource{data: data}).budget(ctx)
	}

	for _, tc := range []struct{ timeout, least, most time.Duration }{
		{2 * time.Hour, 2*time.Hour - time.Minute, 2*time.Hour - waitMargin},
		{30 * time.Second, 20 * time.Second, 27 * time.Second},
		{-time.Second, 0, 0},
	} {
		if got := budget(&kit.ProviderData{}, tc.timeout); got < tc.least || got > tc.most {
			t.Errorf("with %s left, a wait lasts %s, want between %s and %s", tc.timeout, got, tc.least, tc.most)
		}
	}

	if got := budget(&kit.ProviderData{ReadBackBudget: time.Second}, time.Hour); got != time.Second {
		t.Errorf("with a read-back budget of 1s, a wait lasts %s", got)
	}
}

// checkDiagnostic compares d with want, a part of its summary or detail; ""
// wants none.
func checkDiagnostic(t *testing.T, d diag.Diagnostic, want string) {
	t.Helper()

	switch {
	case want == "" && d != nil:
		t.Errorf("got %q: %s, want no diagnostic", d.Summary(), d.Detail())
	case want != "" && d == nil:
		t.Errorf("got no diagnostic, want one with %q", want)
	case want != "" && !strings.Contains(d.Summary()+": "+d.Detail(), want):
		t.Errorf("got %q: %s, want one with %q", d.Summary(), d.Detail(), want)
	}
}

func TestQueueRefusal(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		queue dsmpkgcenter.Queue
		want  string
	}{
		{"alone", dsmpkgcenter.Queue{Packages: []string{"A"}}, ""},
		{"with others", dsmpkgcenter.Queue{Packages: []string{"B", "C", "A"}}, `Installing "A" also installs B, C.`},
		{"conflict", dsmpkgcenter.Queue{Packages: []string{"A"}, Conflicts: []string{"A::B"}}, "next to installed packages: B."},
		{"unavailable", dsmpkgcenter.Queue{Missing: []string{"B"}, Broken: []string{"C"}, Paused: []string{"D"}}, "cannot install now: B, C, D."},
		{"empty", dsmpkgcenter.Queue{}, `no step for installing "A"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkDiagnostic(t, queueRefusal("A", tc.queue), tc.want)
		})
	}
}

func TestChooseVolume(t *testing.T) {
	t.Parallel()

	system, hidden, none := dsmpkgcenter.InstallTypeSystem, dsmpkgcenter.InstallTypeSystemHidden, ""
	several := []string{"/volume1", "/volume2"}

	for _, tc := range []struct {
		name        string
		installType *string
		configured  types.String
		offered     []string
		volume      string
		want        string
	}{
		{"the only one", nil, types.StringUnknown(), []string{"/volume1"}, "/volume1", ""},
		{"configured", nil, types.StringValue("/volume2"), several, "/volume2", ""},
		{"several", nil, types.StringUnknown(), several, "", "DSM offers /volume1, /volume2 for packages"},
		{"several, empty install type", &none, types.StringUnknown(), several, "", "DSM offers /volume1, /volume2 for packages"},
		{"not offered", nil, types.StringValue("/volume2"), []string{"/volume1"}, "", "DSM does not offer /volume2 for packages; it offers /volume1."},
		{"none", nil, types.StringNull(), nil, "", "No volume for packages"},
		{"none, configured", nil, types.StringValue("/volume1"), nil, "", "No volume for packages"},
		// DSM installs a system package with DSM itself, whatever volume it is
		// sent, so it needs no choice among several.
		{"system, several", &system, types.StringUnknown(), several, "/volume1", ""},
		{"system, the only one", &system, types.StringNull(), []string{"/volume2"}, "/volume2", ""},
		{"hidden system, several", &hidden, types.StringUnknown(), several, "/volume1", ""},
		{"system, configured", &system, types.StringValue("/volume1"), several, "", `package "A" with DSM itself and lists it on no volume`},
		{"system, configured elsewhere", &system, types.StringValue("/volume9"), several, "", "leave volume unset"},
		{"system, none", &system, types.StringUnknown(), nil, "", "No volume for packages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			entry := dsmpkgcenter.CatalogEntry{ID: "A", InstallType: tc.installType}

			volume, d := chooseVolume(entry, tc.configured, tc.offered)
			if volume != tc.volume {
				t.Errorf("volume = %q, want %q", volume, tc.volume)
			}

			checkDiagnostic(t, d, tc.want)
		})
	}
}

// An install after which DSM lists no package saves nothing, and says what to do
// if the package appears later. One DSM reports failed has nothing to import.
func TestReportNotInstalled(t *testing.T) {
	t.Parallel()

	lost := kit.Problemf("the reply was lost")

	for _, tc := range []struct {
		name    string
		sendErr error
		in      installation
		want    []string
	}{
		{"accepted", nil, installation{}, []string{"import it with an import block"}},
		{"reply lost", lost, installation{}, []string{"the reply was lost", "import it with an import block"}},
		{"unreadable", nil, installation{err: kit.Problemf("no answer")}, []string{"no answer", "import it with an import block"}},
		{"failed", nil, installation{done: true, failure: taskError("A", 4540)}, []string{"DSM error 4540"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var diags diag.Diagnostics
			reportNotInstalled(&diags, "A", tc.sendErr, tc.in)

			if len(diags) != len(tc.want) {
				t.Fatalf("got %d diagnostics, want %d: %v", len(diags), len(tc.want), diags)
			}

			for i, want := range tc.want {
				checkDiagnostic(t, diags[i], want)
			}
		})
	}
}

// While DSM installs a package, its list may not name the volume yet.
func TestObserveVolume(t *testing.T) {
	t.Parallel()

	installing, running, path := "installing", dsmpkgcenter.StatusRunning, "/volume2/@appstore/A"

	for _, tc := range []struct {
		name string
		p    dsmpkgcenter.Package
		prev types.String
		want types.String
	}{
		{"listed", dsmpkgcenter.Package{Status: &running, Path: &path}, types.StringValue("/volume1"), types.StringValue("/volume2")},
		{"not listed yet", dsmpkgcenter.Package{Status: &installing}, types.StringValue("/volume1"), types.StringValue("/volume1")},
		{"not listed yet, unknown", dsmpkgcenter.Package{Status: &installing}, types.StringUnknown(), types.StringNull()},
		{"on none", dsmpkgcenter.Package{Status: &running}, types.StringValue("/volume1"), types.StringNull()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := observe(packageResourceModel{Volume: tc.prev}, tc.p).Volume; !got.Equal(tc.want) {
				t.Errorf("volume = %s, want %s", got, tc.want)
			}
		})
	}
}
