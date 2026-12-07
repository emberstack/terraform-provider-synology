package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// An authoritative list applied from a plan made before someone added an
// entry in DSM: the apply refuses instead of dropping an entry no plan
// showed. Plan reads the list once, apply again, so the change lands at the
// second read.
func TestChrootRuleAddedAfterPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }, { user = \"tfacc-b\", root = \"tfacc-ftp\" }]\n"),
				Check:  chrootHolds(f, "user:tfacc-a:/tfacc-ftp", "user:tfacc-b:/tfacc-ftp"),
			},
			{
				PreConfig:   func() { f.AddFTPChrootRuleOnRead(2, "user", "tfacc-c", "/tfacc-ftp") },
				Config:      config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				ExpectError: regexp.MustCompile(`(?s)FTP chroot rules \(rules\) changed after the plan.*terraform\s+plan\s+again`),
			},
			{
				// The next plan shows the rule and removes it.
				Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				Check:  chrootHolds(f, "user:tfacc-a:/tfacc-ftp"),
			},
		},
	})
}

// The failed apply above wrote nothing: the rule added after the plan is
// still in DSM when the apply stops.
func TestChrootRuleAddedAfterPlanKept(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }, { user = \"tfacc-b\", root = \"tfacc-ftp\" }]\n")},
			{
				PreConfig:   func() { f.AddFTPChrootRuleOnRead(2, "user", "tfacc-c", "/tfacc-ftp") },
				Config:      config(f, typ, "  rules = [{ user = \"tfacc-a\", root = \"tfacc-ftp\" }]\n"),
				ExpectError: regexp.MustCompile(`changed after the plan`),
			},
		},
	})

	want := []string{"user:tfacc-a:/tfacc-ftp", "user:tfacc-b:/tfacc-ftp", "user:tfacc-c:/tfacc-ftp"}
	if got := f.FTPChrootRules(); !slices.Equal(got, want) {
		t.Fatalf("DSM's chroot rules are %v, want %v", got, want)
	}
}

// DFS links and Time Machine shares share the engine: a link or share added
// after the plan stops the apply.
func TestAuthoritativeListsChangedAfterPlan(t *testing.T) {
	t.Parallel()

	link := func(name string) map[string]any {
		return map[string]any{"enabled": true, "link_name": name, "link_to": "/tfacc-dfs", "source_folder": dfsTarget + "tfacc"}
	}

	cases := []struct {
		name, typ, first, second string
		setup                    func(f *dsmfake.Fake)
		change                   func(f *dsmfake.Fake)
		kept                     check
	}{
		{
			name: "dfs", typ: "synology_fileservice_smb_dfs_links",
			first: `  links = [{ folder = "/tfacc-dfs", name = "tfacc-a", server = "nas.example.com", share = "tfacc", enabled = true },
    { folder = "/tfacc-dfs", name = "tfacc-b", server = "nas.example.com", share = "tfacc", enabled = true }]`,
			second: `  links = [{ folder = "/tfacc-dfs", name = "tfacc-a", server = "nas.example.com", share = "tfacc", enabled = true }]`,
			change: func(f *dsmfake.Fake) {
				f.SetFileServiceSettingOnRead(2, apiMSDFS, "rules", []any{link("tfacc-a"), link("tfacc-b"), link("tfacc-c")})
			},
			kept: check{apiMSDFS, "rules", []any{link("tfacc-a"), link("tfacc-b"), link("tfacc-c")}},
		},
		{
			name: "time_machine", typ: "synology_fileservice_time_machine",
			setup: func(f *dsmfake.Fake) {
				for _, n := range []string{"tfacc-a", "tfacc-b", "tfacc-c"} {
					f.Shares = append(f.Shares, map[string]any{"name": n, "vol_path": "/volume1", "uuid": "u-" + n})
				}
			},
			first:  `  shares = ["tfacc-a", "tfacc-b"]`,
			second: `  shares = ["tfacc-a"]`,
			change: func(f *dsmfake.Fake) {
				f.SetFileServiceSettingOnRead(2, apiTimeMachine, "time_machine_shares", []any{"tfacc-a", "tfacc-b", "tfacc-c"})
			},
			kept: check{apiTimeMachine, "time_machine_shares", []any{"tfacc-a", "tfacc-b", "tfacc-c"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.setup != nil {
				tc.setup(f)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{
					{Config: config(f, tc.typ, tc.first)},
					{
						PreConfig:   func() { tc.change(f) },
						Config:      config(f, tc.typ, tc.second),
						ExpectError: regexp.MustCompile(`changed after the plan`),
					},
					{
						// The refused apply wrote nothing: DSM still holds
						// the entry added after the plan, until this plan
						// shows its removal.
						PreConfig: func() {
							if err := holds(f, tc.kept.api, tc.kept.key, tc.kept.want)(nil); err != nil {
								t.Error(err)
							}
						},
						Config: config(f, tc.typ, tc.second),
					},
				},
			})
		})
	}
}

// A list DSM changed after the plan into exactly the configured one is not
// written, so nothing is dropped and the apply goes on with the other
// settings of the part.
func TestAuthoritativeListNotWritten(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-a", "vol_path": "/volume1", "uuid": "u-a"},
		map[string]any{"name": "tfacc-b", "vol_path": "/volume1", "uuid": "u-b"})

	const typ = "synology_fileservice_time_machine"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  shares = [\"tfacc-a\"]\n  afp_enabled = false\n")},
			{
				// Someone adds tfacc-b in DSM after the plan that adds it.
				PreConfig: func() {
					f.SetFileServiceSettingOnRead(2, apiTimeMachine, "time_machine_shares", []any{"tfacc-a", "tfacc-b"})
				},
				Config: config(f, typ, "  shares = [\"tfacc-a\", \"tfacc-b\"]\n  afp_enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiTimeMachine, "enable_afp_time_machine", true),
					holds(f, apiTimeMachine, "time_machine_shares", []any{"tfacc-a", "tfacc-b"}),
					sent(f, apiTimeMachine+".set", "enable_afp_time_machine"),
				),
			},
		},
	})
}

// Turning SMB3 directory leasing on with the scope unmanaged keeps DSM's
// scope: DSM resets it to all unless it is sent, so the provider sends the
// current one.
func TestSMBLeasingKeepsUnmanagedScope(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFileServiceSetting(apiSMB, "enable_smb3_directory_leasing", false)
	f.SetFileServiceSetting(apiSMB, "smb3_directory_leasing_scope", "home_only")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_fileservice_smb", "  smb3_directory_leasing = true\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, apiSMB, "enable_smb3_directory_leasing", true),
				holds(f, apiSMB, "smb3_directory_leasing_scope", "home_only"),
				resource.TestCheckResourceAttr("synology_fileservice_smb.test", "smb3_directory_leasing_scope", "home_only"),
			),
		}},
	})
}

// The NFS custom ports refuse DSM's own web ports at plan time.
func TestNFSAdvancedRefusesWebPorts(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, "synology_fileservice_nfs_advanced", "  custom_ports_enabled = true\n  statd_port = 5001\n  nlm_port = 40002\n"),
				ExpectError: regexp.MustCompile(`Port 5001 is DSM's own web port`),
			},
			{
				Config:      config(f, "synology_fileservice_nfs_advanced", "  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 5000\n"),
				ExpectError: regexp.MustCompile(`Port 5000 is DSM's own web port`),
			},
		},
	})

	if f.Calls(apiNFSAdvanced+".set") != 0 {
		t.Fatal("a set was sent for a refused port")
	}
}

// Cross-field rules wait for values known only at apply: a passive range
// whose upper end comes from another resource plans and applies.
func TestFTPPassiveRangeUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: acctest.FakeConfig(f, `
resource "terraform_data" "hi" {
  input = 56010
}

resource "synology_fileservice_ftp" "test" {
  custom_passive_ports = true
  passive_port_min     = 56000
  passive_port_max     = terraform_data.hi.output
}
`),
				Check: holds(f, apiFTP, "custom_port", "56000:56010"),
			},
		},
	})

	// A range left half-configured is still refused.
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_fileservice_ftp", "  passive_port_min = 56000\n"),
			ExpectError: regexp.MustCompile(`Incomplete passive range`),
		}},
	})
}

// The same holds for the NFS custom ports and the SMB pairs: an unknown
// value does not trip a rule that needs it.
func TestCrossFieldRulesUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "terraform_data" "late" {
  input = { port = 40002, on = true }
}

resource "synology_fileservice_nfs_advanced" "test" {
  custom_ports_enabled = terraform_data.late.output.on
  statd_port           = 40001
  nlm_port             = terraform_data.late.output.port
}

resource "synology_fileservice_smb" "test" {
  smb2_leases           = true
  opportunistic_locking = terraform_data.late.output.on
}
`),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, apiNFSAdvanced, "nlm_port", 40002),
				holds(f, apiSMB, "enable_smb2_leases", true),
			),
		}},
	})
}

// custom_ports_enabled = true known at plan accepts a port known only at
// apply: the rule asks whether each port is set, not whether it is known.
func TestNFSCustomPortsUnknownPortAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	// The late port changes in every step, so terraform_data plans its
	// output unknown each time.
	nfs := func(late int, statd, nlm string) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "terraform_data" "late" {
  input = %d
}

resource "synology_fileservice_nfs_advanced" "test" {
  custom_ports_enabled = true
  statd_port           = %s
  nlm_port             = %s
}
`, late, statd, nlm))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: nfs(40002, "40001", "terraform_data.late.output"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiNFSAdvanced, "custom_port_enable", 1),
					holds(f, apiNFSAdvanced, "statd_port", 40001),
					holds(f, apiNFSAdvanced, "nlm_port", 40002),
				),
			},
			{
				Config: nfs(40003, "terraform_data.late.output", "40004"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiNFSAdvanced, "statd_port", 40003),
					holds(f, apiNFSAdvanced, "nlm_port", 40004),
				),
			},
		},
	})
}

// Every SFTP write carries the port DSM has, as DSM's own page sends it, so
// a write never moves the SSH server's listener (the fake fails a write
// that would).
func TestSFTPWriteKeepsPort(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFileServiceSetting(apiSFTP, "portnum", 2222)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config: config(f, "synology_fileservice_sftp", "  enabled = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSFTP, "enable", true),
					holds(f, apiSFTP, "portnum", 2222),
					sent(f, apiSFTP+".set", "enable", "portnum"),
					resource.TestCheckResourceAttr("synology_fileservice_sftp.test", "port", "2222"),
				),
			},
			{
				Config: config(f, "synology_fileservice_sftp", "  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSFTP, "portnum", 2222),
					sent(f, apiSFTP+".set", "enable", "portnum"),
				),
			},
		},
	})
}

// Several rsync accounts created, changed and destroyed in one run all take
// the account lock in turn: the fake holds each write open and fails the
// test when another one arrives meanwhile.
func TestRsyncAccountsInParallel(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.HoldRsyncAccountWrites(50 * time.Millisecond)
	names := []string{"tfacc-r1", "tfacc-r2", "tfacc-r3", "tfacc-r4"}

	for i, n := range names {
		withUser(f, n, 1100+i)
	}

	cfg := func(version int) string {
		return acctest.FakeConfig(f, fmt.Sprintf(`
resource "synology_fileservice_rsync_account" "test" {
  count               = 4
  user                = "tfacc-r${count.index + 1}"
  password_wo         = "pw-%d"
  password_wo_version = %d
}
`, version, version))
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             accounts(f),
		Steps: []resource.TestStep{
			{Config: cfg(1), Check: accounts(f, names...)},
			{Config: cfg(2), Check: calls(f, apiAccount+".set", len(names))},
		},
	})
}
