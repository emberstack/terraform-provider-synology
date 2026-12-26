package security_test

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Documentation addresses the contract puts on the Auto Block lists.
const (
	allowAddr   = "198.51.100.7"
	allowSubnet = "198.51.100.0/24"
	allowIPv6   = "2001:db8::7"
	denyAddr    = "203.0.113.9"
)

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}

// contract is how the Security panel's APIs answer the calls the provider
// makes. Setting groups get a write of what they hold, then a change of a
// harmless setting that is put back; Auto Block and Account Protection stay
// off, DoS protection is turned on only for the disconnected pppoe adapter.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	firewallReads(t, c)
	dosContract(t, c)
	autoBlockContract(t, c)
	entriesContract(t, c)
	accountProtectionContract(t, c)
	advisorContract(t, c)
}

func firewallReads(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	if fw, err := security.GetFirewall(ctx, c); err != nil || fw.Enabled == nil || fw.Profile == nil || fw.PortCheck == nil {
		t.Errorf("firewall = %+v, %v", fw, err)
	}

	names, err := security.ProfileNames(ctx, c)
	if err != nil || !slices.Contains(names, "default") {
		t.Errorf("profiles = %v, %v; want default among them", names, err)
	}

	if p, err := security.GetProfile(ctx, c, "default"); err != nil {
		t.Errorf("profile default: %v", err)
	} else if _, ok := p.Adapters["global"]; !ok {
		t.Errorf("profile default has adapters %v; want global", p.Adapters)
	}

	if _, err := security.GetProfile(ctx, c, dsmtest.Prefix+"missing"); client.ErrorCode(err) != security.CodeProfileMissing {
		t.Errorf("get of a missing profile answered %v, want code %d", err, security.CodeProfileMissing)
	}

	if adapters, err := security.AdapterNames(ctx, c); err != nil || !slices.Contains(adapters, "global") {
		t.Errorf("adapters = %v, %v", adapters, err)
	}

	if codes, err := security.CountryCodes(ctx, c); err != nil || len(codes) == 0 {
		t.Errorf("countries = %d, %v", len(codes), err)
	}

	if services, err := security.Services(ctx, c); err != nil || len(services) == 0 || services[0].EnableStatus == nil || services[0].ActiveStatus == nil {
		t.Errorf("services = %+v, %v", services, err)
	}

	if ports, err := security.Ports(ctx, c); err != nil || len(ports) == 0 || len(ports[0].Destination) == 0 {
		t.Errorf("ports = %+v, %v", ports, err)
	}
}

func dosContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := security.DoSAdapters(ctx, c)
	if err != nil {
		t.Fatalf("DoS adapters: %v", err)
	}

	names := slices.Sorted(maps.Keys(before))
	if !slices.Contains(names, "pppoe") || slices.Contains(names, "global") {
		t.Fatalf("DoS adapters = %v; want pppoe and not global", names)
	}

	// Every adapter in one get answers what each answered on its own.
	if got, err := security.DoS(ctx, c, names); err != nil || !maps.Equal(got, before) {
		t.Errorf("DoS get of %v = %v, %v; want %v", names, got, err, before)
	}

	if err := security.SetDoS(ctx, c, before); err != nil {
		t.Errorf("DoS set of what DSM has: %v", err)
	}

	on := maps.Clone(before)
	on["pppoe"] = true

	if err := security.SetDoS(ctx, c, on); err != nil {
		t.Errorf("DoS set pppoe on: %v", err)
	}

	if got, err := security.DoS(ctx, c, names); err != nil || !got["pppoe"] || got["eth0"] != before["eth0"] {
		t.Errorf("DoS after turning pppoe on = %v, %v", got, err)
	}

	if err := security.SetDoS(ctx, c, before); err != nil {
		t.Errorf("DoS restore: %v", err)
	}

	if _, err := security.DoS(ctx, c, []string{"global"}); client.ErrorCode(err) != security.CodeBadParameter {
		t.Errorf("DoS get for global answered %v, want code %d", err, security.CodeBadParameter)
	}
}

func autoBlockContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := security.GetAutoBlock(ctx, c)
	if err != nil || before.Enabled == nil || before.Attempts == nil || before.WithinMinutes == nil || before.ExpireDays == nil {
		t.Fatalf("Auto Block = %+v, %v", before, err)
	}

	// A set must carry every setting.
	if err := c.Call(ctx, security.MethodAutoBlockSet, client.Params{"attempts": *before.Attempts}, nil); client.ErrorCode(err) != security.CodeAutoBlockIncomplete {
		t.Errorf("Auto Block set of one key answered %v, want code %d", err, security.CodeAutoBlockIncomplete)
	}

	if err := security.SetAutoBlock(ctx, c, before); err != nil {
		t.Errorf("Auto Block set of what DSM has: %v", err)
	}

	// While Auto Block is off, DSM ignores the other settings.
	within, days := *before.WithinMinutes+1, int64(3)
	changed := before
	changed.WithinMinutes, changed.ExpireDays = &within, &days

	if !*before.Enabled {
		if err := security.SetAutoBlock(ctx, c, changed); err != nil {
			t.Errorf("Auto Block set while off: %v", err)
		}

		if got, err := security.GetAutoBlock(ctx, c); err != nil || deref(got.WithinMinutes) != *before.WithinMinutes {
			t.Errorf("Auto Block within after a set while off = %d, %v; want it unchanged", deref(got.WithinMinutes), err)
		}
	}

	// On, it stores them; it is turned off again at once.
	on := true
	changed.Enabled = &on

	if err := security.SetAutoBlock(ctx, c, changed); err != nil {
		t.Errorf("Auto Block set: %v", err)
	}

	if got, err := security.GetAutoBlock(ctx, c); err != nil || deref(got.WithinMinutes) != within || deref(got.ExpireDays) != 3 ||
		deref(got.Attempts) != *before.Attempts || !deref(got.Enabled) {
		t.Errorf("Auto Block after set = within %d, expire %d, attempts %d, enabled %v, %v", deref(got.WithinMinutes), deref(got.ExpireDays),
			deref(got.Attempts), deref(got.Enabled), err)
	}

	restore := before
	restore.Enabled = &on

	if err := security.SetAutoBlock(ctx, c, restore); err != nil {
		t.Errorf("Auto Block restore of the settings: %v", err)
	}

	if err := security.SetAutoBlock(ctx, c, before); err != nil {
		t.Errorf("Auto Block restore: %v", err)
	}

	if got, err := security.GetAutoBlock(ctx, c); err != nil || deref(got.ExpireDays) != *before.ExpireDays || deref(got.WithinMinutes) != *before.WithinMinutes {
		t.Errorf("Auto Block after the restore = %+v, %v", got, err)
	}
}

func entriesContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	if list, err := security.HoldingList(ctx, c, allowAddr); err != nil || list != "" {
		t.Fatalf("lookup of %s = %q, %v; want on neither list", allowAddr, list, err)
	}

	for _, e := range []struct {
		list, address string
		days          int64
	}{{security.ListAllow, allowAddr, 0}, {security.ListAllow, allowSubnet, 0}, {security.ListAllow, allowIPv6, 0}, {security.ListDeny, denyAddr, 1}} {
		if err := security.AddEntry(ctx, c, e.list, e.address, e.days); err != nil {
			t.Errorf("add %s to %s: %v", e.address, e.list, err)
		}

		got, found, err := security.FindEntry(ctx, c, e.list, e.address)
		if err != nil || !found {
			entries, _ := security.Entries(ctx, c, e.list)
			t.Errorf("%s not listed as sent (%v); the %s list holds %+v", e.address, err, e.list, entries)

			continue
		}

		switch {
		case got.CreatedAt == nil || got.ExpiresAt == nil:
			t.Errorf("%s lacks its dates: %+v", e.address, got)
		case e.days > 0 && *got.ExpiresAt-*got.CreatedAt != e.days*86400:
			t.Errorf("%s expires %d s after it was added, want %d", e.address, *got.ExpiresAt-*got.CreatedAt, e.days*86400)
		case e.days == 0 && *got.ExpiresAt != 0:
			t.Errorf("%s expires at %d, want 0", e.address, *got.ExpiresAt)
		}
	}

	if list, err := security.HoldingList(ctx, c, allowAddr); err != nil || list != security.ListAllow {
		t.Errorf("lookup of %s = %q, %v; want allow", allowAddr, list, err)
	}

	// Without overwrite, an address the allow list holds stays there.
	err := security.AddEntry(ctx, c, security.ListDeny, allowAddr, 0)
	if list, lookupErr := security.HoldingList(ctx, c, allowAddr); lookupErr != nil || list != security.ListAllow {
		t.Errorf("after a block of an allowed address (%v), lookup = %q, %v; want allow", err, list, lookupErr)
	}

	for _, e := range []struct{ list, address string }{
		{security.ListAllow, allowAddr}, {security.ListAllow, allowSubnet}, {security.ListAllow, allowIPv6}, {security.ListDeny, denyAddr},
	} {
		if err := security.RemoveEntry(ctx, c, e.list, e.address); err != nil {
			t.Errorf("remove %s: %v", e.address, err)
		}

		if _, found, err := security.FindEntry(ctx, c, e.list, e.address); err != nil || found {
			t.Errorf("%s still listed after remove (%v)", e.address, err)
		}
	}

	if err := security.RemoveEntry(ctx, c, security.ListAllow, allowAddr); client.ErrorCode(err) != security.CodeNotListed {
		t.Errorf("remove of an absent address answered %v, want code %d", err, security.CodeNotListed)
	}
}

func accountProtectionContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := security.GetAccountProtection(ctx, c)
	if err != nil || before.Enabled == nil || before.UntrustedAttempts == nil || before.TrustedLockMinutes == nil {
		t.Fatalf("Account Protection = %+v, %v", before, err)
	}

	attempts := *before.UntrustedAttempts + 1
	if err := security.SetAccountProtection(ctx, c, security.AccountProtection{UntrustedAttempts: &attempts}); err != nil {
		t.Errorf("Account Protection set: %v", err)
	}

	if got, err := security.GetAccountProtection(ctx, c); err != nil || deref(got.UntrustedAttempts) != attempts ||
		deref(got.TrustedLockMinutes) != *before.TrustedLockMinutes || deref(got.Enabled) != *before.Enabled {
		t.Errorf("Account Protection after set = %+v, %v", got, err)
	}

	if err := security.SetAccountProtection(ctx, c, security.AccountProtection{UntrustedAttempts: before.UntrustedAttempts}); err != nil {
		t.Errorf("Account Protection restore: %v", err)
	}
}

func advisorContract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := security.GetAdvisor(ctx, c)
	if err != nil || before.TaskID == nil || before.Baseline == nil || before.Hour == nil || before.Minute == nil || before.ScheduleEnabled == nil ||
		before.MonthlyReport == nil || before.ReportLocation == nil {
		t.Fatalf("Security Advisor = %+v, %v", before, err)
	}

	schedule := security.Schedule{
		Enabled: *before.ScheduleEnabled, Weekdays: before.Weekdays, Hour: *before.Hour, Minute: *before.Minute, TaskID: *before.TaskID,
	}
	if err := security.SetScan(ctx, c, nil, &schedule); err != nil {
		t.Errorf("schedule set of what DSM has: %v", err)
	}

	moved := schedule
	moved.Weekdays, moved.Minute = []int64{1, 3}, (*before.Minute+7)%60

	if err := security.SetScan(ctx, c, nil, &moved); err != nil {
		t.Errorf("schedule set: %v", err)
	}

	if got, err := security.GetAdvisor(ctx, c); err != nil || !slices.Equal(got.Weekdays, []int64{1, 3}) || deref(got.Minute) != moved.Minute ||
		deref(got.TaskID) != *before.TaskID {
		t.Errorf("after the schedule set: days %v, minute %d, task %d, %v; want [1 3], %d, task %d", got.Weekdays, deref(got.Minute),
			deref(got.TaskID), err, moved.Minute, *before.TaskID)
	}

	if err := security.SetScan(ctx, c, nil, &schedule); err != nil {
		t.Errorf("schedule restore: %v", err)
	}

	monthly := !*before.MonthlyReport
	if err := security.SetAdvisorConf(ctx, c, security.AdvisorConf{MonthlyReport: &monthly}); err != nil {
		t.Errorf("report set: %v", err)
	}

	if got, err := security.GetAdvisor(ctx, c); err != nil || deref(got.MonthlyReport) != monthly {
		t.Errorf("monthly report after set = %v, %v; want %v", deref(got.MonthlyReport), err, monthly)
	}

	if err := security.SetAdvisorConf(ctx, c, security.AdvisorConf{MonthlyReport: before.MonthlyReport}); err != nil {
		t.Errorf("report restore: %v", err)
	}

	for _, baseline := range security.Baselines {
		if items, err := security.Checklist(ctx, c, baseline); err != nil || len(items) == 0 {
			t.Errorf("check list of %s = %d items, %v", baseline, len(items), err)
		}
	}

	// A group that is no baseline is not refused.
	if _, err := security.Checklist(ctx, c, dsmtest.Prefix+"missing"); err != nil {
		t.Errorf("check list of an unknown baseline: %v", err)
	}

	items, err := security.Checklist(ctx, c, *before.Baseline)
	if err != nil {
		t.Fatalf("check list: %v", err)
	}

	var brute security.CheckItem

	for _, item := range items {
		if item.Analyzer == "brute_force_attack" {
			brute = item
		}
	}

	if brute.Config["thresh_fails"] == 0 || brute.Config["thresh_minutes"] == 0 {
		t.Fatalf("the brute-force check has thresholds %v", brute.Config)
	}

	changed := map[string]int64{"thresh_fails": brute.Config["thresh_fails"] + 1, "thresh_minutes": brute.Config["thresh_minutes"]}
	if err := security.SetAlert(ctx, c, brute.Analyzer, brute.Label, changed); err != nil {
		t.Errorf("alert set: %v", err)
	}

	if got, err := security.Checklist(ctx, c, *before.Baseline); err == nil {
		for _, item := range got {
			if item.Analyzer == brute.Analyzer && item.Config["thresh_fails"] != changed["thresh_fails"] {
				t.Errorf("thresholds after set = %v, want %v", item.Config, changed)
			}
		}
	}

	if err := security.SetAlert(ctx, c, brute.Analyzer, brute.Label, brute.Config); err != nil {
		t.Errorf("alert restore: %v", err)
	}

	// DSM keeps the baseline in two places; a change of it writes both.
	other := "company"
	if *before.Baseline == other {
		other = "home"
	}

	for _, baseline := range []string{other, *before.Baseline} {
		if err := security.SetScan(ctx, c, &baseline, nil); err != nil {
			t.Errorf("baseline set to %s: %v", baseline, err)
		}

		if err := security.SetAdvisorConf(ctx, c, security.AdvisorConf{Baseline: &baseline}); err != nil {
			t.Errorf("baseline set to %s in the report settings: %v", baseline, err)
		}

		if got, err := security.GetAdvisor(ctx, c); err != nil || deref(got.Baseline) != baseline {
			t.Errorf("baseline after set = %q, %v; want %q", deref(got.Baseline), err, baseline)
		}
	}
}

func TestSecurityContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Security.AutoBlock.", "SYNO.Core.Security.DoS.", "SYNO.Core.Security.Firewall.get.",
		"SYNO.Core.Security.Firewall.Conf.get.", "SYNO.Core.Security.Firewall.Profile.list.", "SYNO.Core.Security.Firewall.Profile.get.",
		"SYNO.Core.Security.Firewall.Adapter.list.", "SYNO.Core.Security.Firewall.Geoip.list.", "SYNO.Core.SmartBlock.get.",
		"SYNO.Core.SmartBlock.set.", "SYNO.Core.Service.get.", "SYNO.Core.Service.PortInfo.load.", "SYNO.Core.SecurityScan.Conf.get.",
		"SYNO.Core.SecurityScan.Conf.set.", "SYNO.SecurityAdvisor.Conf.get.", "SYNO.SecurityAdvisor.Conf.set.",
		"SYNO.SecurityAdvisor.Conf.Checklist.list.", "SYNO.SecurityAdvisor.Conf.Checklist.Alert.set.")
}

func TestAccSecurityContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.ClearAutoBlockEntries(t, c, allowAddr, allowSubnet, allowIPv6, denyAddr)
	acctest.AutoBlockSnapshot(t, c)
	acctest.AccountProtectionSnapshot(t, c)
	acctest.DoSSnapshot(t, c)
	acctest.AdvisorSnapshot(t, c)
	acctest.AlertSnapshot(t, c, "brute_force_attack", "BruteForceAttack")

	contract(t, c)
}
