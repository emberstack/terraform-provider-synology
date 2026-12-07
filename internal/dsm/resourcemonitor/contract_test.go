package resourcemonitor_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how Resource Monitor answers the calls the provider makes: a
// settings write of the value DSM has, and the life of one system alarm rule,
// including the refusal of an equal rule. Every rule it creates is deleted.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	s, err := resourcemonitor.GetSettings(ctx, c)
	if err != nil || s.HistoryEnabled == nil {
		t.Fatalf("get settings = %+v, %v", s, err)
	}

	if err := resourcemonitor.SetSettings(ctx, c, *s.HistoryEnabled); err != nil {
		t.Fatalf("set settings to what DSM has: %v", err)
	}

	before, err := resourcemonitor.ListRules(ctx, c)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	known := make([]string, 0, len(before))
	for _, r := range before {
		known = append(known, r.ID)
	}

	t.Cleanup(func() {
		rules, err := resourcemonitor.ListRules(ctx, c)
		if err != nil {
			t.Errorf("list rules for cleanup: %v", err)
			return
		}

		for _, r := range rules {
			if !slices.Contains(known, r.ID) {
				if err := resourcemonitor.DeleteRules(ctx, c, r.ID); err != nil {
					t.Errorf("delete rule %s the contract created: %v", r.ID, err)
				}
			}
		}
	})

	spec := resourcemonitor.RuleSpec{
		Type: resourcemonitor.TypeSystem, Service: resourcemonitor.ServiceGeneral, Resource: 0,
		Threshold: 97, Severity: resourcemonitor.SeverityWarning, Enabled: true,
	}

	if err := resourcemonitor.CreateRule(ctx, c, spec); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	rules, err := resourcemonitor.ListRules(ctx, c)
	if err != nil {
		t.Fatalf("list rules: %v", err)
	}

	var created *resourcemonitor.Rule

	for i, r := range rules {
		if !slices.Contains(known, r.ID) {
			created = &rules[i]
		}
	}

	if created == nil || !created.Same(spec) || !dsmtest.True(created.Enabled) {
		t.Fatalf("after create the list shows %+v", rules)
	}

	if created.ID != "0_general_0_0" {
		t.Errorf("the rule's id is %q, want DSM's type_service_resource_severity", created.ID)
	}

	// Another threshold for the same resource and severity is the same rule.
	other := spec
	other.Threshold = 98

	if err := resourcemonitor.CreateRule(ctx, c, other); client.ErrorCode(err) != resourcemonitor.CodeRuleExists {
		t.Errorf("create of an equal rule answered %v, want code %d", err, resourcemonitor.CodeRuleExists)
	}

	changed := spec
	changed.Threshold, changed.Enabled = 96, false

	if err := resourcemonitor.UpdateRule(ctx, c, created.ID, changed); err != nil {
		t.Fatalf("update rule: %v", err)
	}

	if r, found, err := resourcemonitor.FindRule(ctx, c, created.ID); err != nil || !found || !r.Same(changed) || dsmtest.True(r.Enabled) ||
		r.Threshold == nil || *r.Threshold != 96 {
		t.Errorf("after update the rule reads %+v, %v, %v", r, found, err)
	}

	if err := resourcemonitor.DeleteRules(ctx, c, created.ID); err != nil {
		t.Fatalf("delete rule: %v", err)
	}

	if _, found, err := resourcemonitor.FindRule(ctx, c, created.ID); err != nil || found {
		t.Errorf("after delete the rule is found %v, %v", found, err)
	}

}

func TestResourceMonitorContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.ResourceMonitor.")
}

func TestAccResourceMonitorContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)

	contract(t, c)
}
