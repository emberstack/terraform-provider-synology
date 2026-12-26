package resourcemonitor_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Both alarm rule writes explain a rule code rather than showing a bare number.
func TestResourceMonitorRuleCodesExplained(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	writes := map[string]func() error{
		"set": func() error {
			return resourcemonitor.CreateRule(ctx, c, resourcemonitor.RuleSpec{Service: resourcemonitor.ServiceGeneral})
		},
		"delete": func() error { return resourcemonitor.DeleteRules(ctx, c, "0_general_0_0") },
	}

	for method, write := range writes {
		f.FailOnce("SYNO.ResourceMonitor.EventRule."+method, resourcemonitor.CodeRuleExists)

		err := write()
		if client.ErrorCode(err) != resourcemonitor.CodeRuleExists || !strings.Contains(err.Error(), "an alarm rule for the same resource and severity exists") {
			t.Errorf("%s answered %v; want code %d with its meaning", method, err, resourcemonitor.CodeRuleExists)
		}
	}
}
