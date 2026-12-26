package appportal_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestRuleWriteGuard: with the write guard on, no rule for every host reaches
// DSM, whatever its description and port: on one of DSM's own ports it would
// answer in DSM's place.
func TestRuleWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	named := rule("fake", "-guard")
	if err := appportal.CreateRule(ctx, c, named); err != nil {
		t.Fatalf("create of a rule with a prefixed host: %v", err)
	}

	stored := findRule(t, c, named)

	for _, port := range []int64{443, 5001, 15443} {
		every := rule("fake", "-every")
		every.Source.Host, every.Source.Port = nil, port

		if err := appportal.CreateRule(ctx, c, every); err == nil {
			t.Errorf("create of a rule for every host on port %d passed the write guard", port)
		}

		update := stored
		update.Source.Host, update.Source.Port = nil, port

		if err := appportal.UpdateRule(ctx, c, stored, update); err == nil {
			t.Errorf("update to a rule for every host on port %d passed the write guard", port)
		}
	}

	const api = "SYNO.Core.AppPortal.ReverseProxy"
	if n := f.Calls(api + ".create"); n != 1 {
		t.Errorf("%d creates reached DSM, want the prefixed one only", n)
	}

	if n := f.Calls(api + ".update"); n != 0 {
		t.Errorf("%d updates reached DSM, want none", n)
	}
}
