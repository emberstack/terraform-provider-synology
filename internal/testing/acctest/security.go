package acctest

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	dsmsnmp "github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
	dsmterminal "github.com/emberstack/terraform-provider-synology/internal/dsm/terminal"
)

// Snapshots of the Security panel's setting groups, SNMP and Terminal, for
// settings tests: each reads the writable settings before the test and puts
// them back when it ends (SettingsSnapshot). Auto Block and Account
// Protection are restored before the sweeps, so a test that turns them on
// leaves them on no longer than it runs.

func secDeref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}

// AutoBlockSnapshot restores Auto Block's settings when the test ends. DSM
// stores attempts, window and expiry only while Auto Block is on, so a
// restore to off that must change them writes them with Auto Block on first.
func AutoBlockSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (dsmsecurity.AutoBlock, error) {
		return dsmsecurity.GetAutoBlock(ctx, c)
	}, func(ctx context.Context, s dsmsecurity.AutoBlock) error {
		now, err := dsmsecurity.GetAutoBlock(ctx, c)
		if err != nil {
			return err
		}

		if !secDeref(s.Enabled) && (secDeref(now.Attempts) != secDeref(s.Attempts) || secDeref(now.WithinMinutes) != secDeref(s.WithinMinutes) ||
			secDeref(now.ExpireDays) != secDeref(s.ExpireDays)) {
			on := s
			enabled := true
			on.Enabled = &enabled

			if err := dsmsecurity.SetAutoBlock(ctx, c, on); err != nil {
				return err
			}
		}

		return dsmsecurity.SetAutoBlock(ctx, c, s)
	})
}

// AccountProtectionSnapshot restores Account Protection's settings when the
// test ends.
func AccountProtectionSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (dsmsecurity.AccountProtection, error) {
		return dsmsecurity.GetAccountProtection(ctx, c)
	}, func(ctx context.Context, s dsmsecurity.AccountProtection) error {
		return dsmsecurity.SetAccountProtection(ctx, c, s)
	})
}

// DoSSnapshot restores DoS protection on every interface when the test ends.
func DoSSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (map[string]bool, error) {
		return dsmsecurity.DoSAdapters(ctx, c)
	}, func(ctx context.Context, s map[string]bool) error {
		return dsmsecurity.SetDoS(ctx, c, s)
	})
}

// advisorSettings are Security Advisor's writable settings.
type advisorSettings struct {
	Baseline       string
	Enabled        bool
	Weekdays       []int64
	Hour, Minute   int64
	Daily, Monthly bool
	Location       string
}

// AdvisorSnapshot restores Security Advisor's baseline, schedule and report
// settings when the test ends. The schedule goes back into the task DSM
// keeps it in.
func AdvisorSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (advisorSettings, error) {
		a, err := dsmsecurity.GetAdvisor(ctx, c)

		return advisorSettings{
			Baseline: secDeref(a.Baseline), Enabled: secDeref(a.ScheduleEnabled), Weekdays: a.Weekdays, Hour: secDeref(a.Hour),
			Minute: secDeref(a.Minute), Daily: secDeref(a.DailyReport), Monthly: secDeref(a.MonthlyReport), Location: secDeref(a.ReportLocation),
		}, err
	}, func(ctx context.Context, s advisorSettings) error {
		a, err := dsmsecurity.GetAdvisor(ctx, c)
		if err != nil {
			return err
		}

		// The baseline is written only when it changed: a write of it resets
		// the custom checklist's real-time checks.
		var baseline *string
		if secDeref(a.Baseline) != s.Baseline {
			baseline = &s.Baseline
		}

		schedule := &dsmsecurity.Schedule{Enabled: s.Enabled, Weekdays: s.Weekdays, Hour: s.Hour, Minute: s.Minute, TaskID: secDeref(a.TaskID)}
		if err := dsmsecurity.SetScan(ctx, c, baseline, schedule); err != nil {
			return err
		}

		conf := dsmsecurity.AdvisorConf{Baseline: baseline, DailyReport: &s.Daily, MonthlyReport: &s.Monthly}
		if secDeref(a.ReportLocation) != s.Location {
			conf.ReportLocation = &s.Location
		}

		return dsmsecurity.SetAdvisorConf(ctx, c, conf)
	})
}

// AlertSnapshot restores the thresholds of the real-time check
// analyzer/label when the test ends. It fails the test when the check list in
// force does not have the check.
func AlertSnapshot(t *testing.T, c *client.Client, analyzer, label string) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (map[string]int64, error) {
		items, err := dsmsecurity.CurrentChecklist(ctx, c)
		if err != nil {
			return nil, err
		}

		for _, item := range items {
			if item.Analyzer == analyzer && item.Label == label {
				return item.Config, nil
			}
		}

		return nil, fmt.Errorf("the Security Advisor check list has no check %s/%s", analyzer, label)
	}, func(ctx context.Context, config map[string]int64) error {
		return dsmsecurity.SetAlert(ctx, c, analyzer, label, config)
	})
}

// terminalSettings are the terminal settings a test may change.
type terminalSettings struct {
	SSH, Telnet bool
	Port        int64
	Ciphers     []string
	Kex         []string
	MACs        []string
}

// TerminalSnapshot restores SSH, its port, Telnet and the SSH algorithms when
// the test ends.
func TerminalSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	SettingsSnapshot(t, func(ctx context.Context) (terminalSettings, error) {
		s, err := dsmterminal.Get(ctx, c)

		return terminalSettings{
			SSH: secDeref(s.SSHEnabled), Telnet: secDeref(s.TelnetEnabled), Port: secDeref(s.SSHPort),
			Ciphers: dsmterminal.InUse(s.Ciphers), Kex: dsmterminal.InUse(s.KexAlgorithms), MACs: dsmterminal.InUse(s.MACs),
		}, err
	}, func(ctx context.Context, s terminalSettings) error {
		now, err := dsmterminal.Get(ctx, c)
		if err != nil {
			return err
		}

		// DSM moves the port only in a set that leaves SSH on: a port a test
		// moved goes back with SSH on, before SSH is put back.
		if secDeref(now.SSHPort) != s.Port {
			on := true
			if err := dsmterminal.Set(ctx, c, dsmterminal.Write{SSHEnabled: &on, SSHPort: &s.Port}); err != nil {
				return err
			}
		}

		return dsmterminal.Set(ctx, c, dsmterminal.Write{
			SSHEnabled: &s.SSH, TelnetEnabled: &s.Telnet, Ciphers: s.Ciphers, KexAlgorithms: s.Kex, MACs: s.MACs,
		})
	})
}

// snmpSettings are what an SNMP test may change while SNMP starts off.
type snmpSettings struct {
	Enabled, V1V2C, V3, HasCommunity bool
	User, Name, Location, Contact    string
}

// codeSNMPBusy was seen when one SNMP write follows another closely; the same
// write went through seconds later.
const codeSNMPBusy = 2201

// snmpWrite sends an SNMP write again while DSM answers codeSNMPBusy.
func snmpWrite(ctx context.Context, write func() error) error {
	for range 4 {
		err := write()
		if client.ErrorCode(err) != codeSNMPBusy {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(3 * time.Second):
		}
	}

	return write()
}

// forgetSNMP turns SNMP off and makes DSM forget the SNMPv3 user and the
// community, which takes a set of only enable_snmp false sent while SNMP is
// off already.
func forgetSNMP(ctx context.Context, c *client.Client) error {
	if err := snmpWrite(ctx, func() error { return dsmsnmp.Set(ctx, c, dsmsnmp.Write{}) }); err != nil {
		return err
	}

	return snmpWrite(ctx, func() error {
		return c.Call(ctx, dsmsnmp.MethodSet, client.Params{"enable_snmp": false}, nil)
	})
}

// SNMPSnapshot restores SNMP when the test ends. It needs SNMP off before the
// test, with no SNMPv3 user and no community, as on the test DSM, and skips
// the test otherwise: their secrets cannot be read back to restore them. An
// SNMPv3 user with the test prefix is what a killed run left, on or off: it is
// removed first, with SNMP turned off, so that it is never the state a test
// restores. What the descriptive fields held before that run is lost, so they
// are kept as found.
//
// DSM keeps the descriptive fields only while SNMP is on, so a restore that
// must change them turns SNMP on with a throwaway SNMPv3 user first.
func SNMPSnapshot(t *testing.T, c *client.Client) {
	t.Helper()

	read := func(ctx context.Context) (snmpSettings, error) {
		s, err := dsmsnmp.Get(ctx, c)

		return snmpSettings{
			Enabled: s.On(), V1V2C: s.V1V2COn(), V3: s.V3On(), HasCommunity: s.HasCommunity,
			User: secDeref(s.V3User), Name: secDeref(s.SystemName), Location: secDeref(s.Location), Contact: secDeref(s.Contact),
		}, err
	}

	before, err := read(context.Background())
	if err != nil {
		t.Fatalf("reading SNMP before the test: %v", err)
	}

	if strings.HasPrefix(before.User, Prefix) {
		before = snmpSettings{Name: before.Name, Location: before.Location, Contact: before.Contact}

		if err := restoreSettings(context.Background(), restoreBudget, before, read, func(ctx context.Context, _ snmpSettings) error {
			return forgetSNMP(ctx, c)
		}); err != nil {
			t.Fatalf("turning off the SNMP a killed run left: %v; turn it off in Control Panel > Terminal & SNMP", err)
		}
	}

	if before.Enabled || before.HasCommunity || before.User != "" {
		t.Skip("SNMP is on on this DSM, or it holds an SNMPv3 user or a community; the SNMP tests could not put their secrets back")
	}

	SettingsSnapshot(t, read, func(ctx context.Context, s snmpSettings) error {
		now, err := read(ctx)
		if err != nil {
			return err
		}

		if now.Name != s.Name || now.Location != s.Location || now.Contact != s.Contact {
			user, auth := Prefix+"restore", "SHA"
			if err := snmpWrite(ctx, func() error {
				return dsmsnmp.Set(ctx, c, dsmsnmp.Write{
					Enabled: true, V3Enabled: true, V3User: &user, V3AuthProtocol: &auth, V3AuthPassword: client.NewSecret(rand.Text()),
					SystemName: &s.Name, Location: &s.Location, Contact: &s.Contact,
				})
			}); err != nil {
				return err
			}
		}

		return forgetSNMP(ctx, c)
	})
}

// ClearAutoBlockEntries takes addresses off both Auto Block lists now and
// when the test ends. No sweep covers the lists, whose entries have no
// names; the write guard admits documentation addresses only.
func ClearAutoBlockEntries(t *testing.T, c *client.Client, addresses ...string) {
	t.Helper()

	remove := func() error {
		ctx := context.Background()

		for _, list := range []string{dsmsecurity.ListAllow, dsmsecurity.ListDeny} {
			entries, err := dsmsecurity.Entries(ctx, c, list)
			if err != nil {
				return err
			}

			for _, e := range entries {
				if slices.Contains(addresses, e.Address) {
					if err := dsmsecurity.RemoveEntry(ctx, c, list, e.Address); err != nil {
						return err
					}
				}
			}
		}

		return nil
	}

	if err := remove(); err != nil {
		t.Fatalf("clearing Auto Block entries before the test: %v", err)
	}

	t.Cleanup(func() {
		if err := remove(); err != nil {
			t.Errorf("clearing Auto Block entries after the test: %v; remove them in Control Panel > Security > Protection", err)
		}
	})
}
