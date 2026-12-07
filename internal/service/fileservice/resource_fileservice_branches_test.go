package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// DSM turns the leases off with op locks; the plan shows them as known after
// apply, so the apply is consistent, and state shows what DSM did.
func TestSMBCascade(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	const typ = "synology_fileservice_smb"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  opportunistic_locking = true\n")},
			{
				Config: config(f, typ, "  opportunistic_locking = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(typ+".test", tfpath("smb2_leases")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(typ+".test", "smb2_leases", "false"),
					resource.TestCheckResourceAttr(typ+".test", "smb3_directory_leasing", "false"),
					sent(f, apiSMB+".set", "enable_op_lock", "enable_samba"),
				),
			},
			{
				// Turning directory leasing on sends the configured scope
				// with it, so DSM does not reset it.
				Config: config(f, typ, "  opportunistic_locking = true\n  smb3_directory_leasing = true\n  smb3_directory_leasing_scope = \"home_only\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSMB, "smb3_directory_leasing_scope", "home_only"),
					sent(f, apiSMB+".set", "enable_op_lock", "enable_samba", "enable_smb3_directory_leasing", "smb3_directory_leasing_scope"),
				),
			},
		},
	})
}

// A change in DSM to an unmanaged setting plans nothing; to a managed one,
// plans it back.
func TestSettingsDrift(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	const typ = "synology_fileservice_afp"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  apply_default_umask = true\n")},
			{
				PreConfig: func() { f.SetFileServiceSetting(apiAFP, "enable_disconnect_quick", true) },
				Config:    config(f, typ, "  apply_default_umask = true\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
				Check: resource.TestCheckResourceAttr(typ+".test", "quick_disconnect", "true"),
			},
			{
				PreConfig: func() { f.SetFileServiceSetting(apiAFP, "enable_umask", false) },
				Config:    config(f, typ, "  apply_default_umask = true\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiAFP, "enable_umask", true),
					calls(f, apiAFP+".set", 2),
				),
			},
		},
	})
}

// A configuration DSM already shows writes nothing.
func TestSettingsNoChange(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_fileservice_smb", "  enabled = true\n  workgroup = \"WORKGROUP\"\n"),
			Check:  calls(f, apiSMB+".set", 0),
		}},
	})
}

func TestSettingsWriteFailures(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		umask  bool
	}{
		"refused":  {func(f *dsmfake.Fake) { f.FailOnce(apiAFP+".set", 2101) }, `Writing DSM AFP service`, false},
		"ignored":  {func(f *dsmfake.Fake) { f.IgnoreOnce(apiAFP + ".set") }, `DSM accepted the change, but did not show it`, false},
		"lost":     {func(f *dsmfake.Fake) { f.FailAfterOnce(apiAFP+".set", 100) }, ``, true},
		"get fail": {func(f *dsmfake.Fake) { f.FailOnce(apiAFP+".get", 105) }, `Reading DSM AFP service before the change`, false},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			tc.inject(f)

			step := resource.TestStep{Config: config(f, "synology_fileservice_afp", "  apply_default_umask = true\n")}
			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{step},
			})

			if got := f.FileServiceSetting(apiAFP, "enable_umask"); got != tc.umask {
				t.Errorf("DSM enable_umask = %v, want %v", got, tc.umask)
			}

			if n := f.Calls(apiAFP + ".set"); n > 1 {
				t.Errorf("%d set calls; a write is never sent twice", n)
			}
		})
	}
}

func TestSettingsValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ typ, body, want string }{
		"smb leases need op locks":    {"synology_fileservice_smb", "  opportunistic_locking = false\n  smb2_leases = true\n", `smb2_leases = true needs\s+opportunistic_locking = true`},
		"smb protocols":               {"synology_fileservice_smb", "  min_protocol = \"smb2_large_mtu\"\n  max_protocol = \"smb2\"\n", `is below min_protocol`},
		"smb min smb3":                {"synology_fileservice_smb", "  min_protocol = \"smb3\"\n", `is not one of`},
		"smb encryption":              {"synology_fileservice_smb", "  max_protocol = \"smb2\"\n  transport_encryption = \"required\"\n", `needs max_protocol`},
		"smb encryption op locks":     {"synology_fileservice_smb", "  transport_encryption = \"required\"\n  opportunistic_locking = true\n", `turns opportunistic\s+locking off`},
		"smb veto pattern":            {"synology_fileservice_smb", "  veto_files = \"*.tmp\"\n", `patterns between slashes`},
		"smb veto empty":              {"synology_fileservice_smb", "  veto_files_enabled = true\n  veto_files = \"\"\n", `ignores an empty veto file list`},
		"smb workgroup":               {"synology_fileservice_smb", "  workgroup = \"a workgroup that is long\"\n", `1 to 15`},
		"smb wins":                    {"synology_fileservice_smb", "  wins_server = \"nas.example.com\"\n", `not an IPv4`},
		"smb wide links":              {"synology_fileservice_smb", "  symlinks = false\n  wide_links = true\n", `wide_links = true needs`},
		"nfs protocol":                {"synology_fileservice_nfs", "  max_protocol = \"nfs5\"\n", `is not one of`},
		"nfs same ports":              {"synology_fileservice_nfs_advanced", "  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 40001\n", `must differ`},
		"nfs ports without custom":    {"synology_fileservice_nfs_advanced", "  statd_port = 40001\n  nlm_port = 40002\n", `need\s+custom_ports_enabled`},
		"nfs custom without ports":    {"synology_fileservice_nfs_advanced", "  custom_ports_enabled = true\n", `needs statd_port`},
		"nfs size":                    {"synology_fileservice_nfs_advanced", "  read_size = 1000\n", `4096, 8192`},
		"ftp web port":                {"synology_fileservice_ftp", "  port = 5001\n", `DSM's own web port`},
		"ftp half range":              {"synology_fileservice_ftp", "  passive_port_min = 56000\n", `together`},
		"ftp reversed range":          {"synology_fileservice_ftp", "  passive_port_min = 56010\n  passive_port_max = 56000\n", `below\s+passive_port_min`},
		"ftp port in range":           {"synology_fileservice_ftp", "  port = 56005\n  passive_port_min = 56000\n  passive_port_max = 56010\n", `inside the passive range`},
		"ftp connections":             {"synology_fileservice_ftp", "  max_connections_per_ip = 1\n", `0 \(none\) or 2 to 10`},
		"ftp timeout":                 {"synology_fileservice_ftp", "  idle_timeout = 0\n", `between 1 and 7200`},
		"ftp external ip empty":       {"synology_fileservice_ftp", "  external_ip = \"\"\n", `refuses an empty external address`},
		"ftp external ip":             {"synology_fileservice_ftp", "  external_ip = \"wan\"\n", `not an IPv4`},
		"tftp relative root":          {"synology_fileservice_tftp", "  root_folder = \"tfacc-x/boot\"\n", `absolute, clean path`},
		"tftp client":                 {"synology_fileservice_tftp", "  allowed_clients_start = \"any\"\n", `not an IPv4`},
		"tftp permission":             {"synology_fileservice_tftp", "  permission = \"r\"\n", `is not one of`},
		"time machine share path":     {"synology_fileservice_time_machine", "  shares = [\"a/b\"]\n", `not a shared folder's name`},
		"chroot user and group":       {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"u\", group = \"g\", root = \"home\" }]\n", `exactly one of user and group`},
		"chroot neither":              {"synology_fileservice_ftp_chroot_rules", "  rules = [{ root = \"home\" }]\n", `exactly one of user and group`},
		"chroot repeated":             {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"u\", root = \"home\" }, { user = \"u\", root = \"s\" }]\n", `repeats user u`},
		"chroot root path":            {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"u\", root = \"/s\" }]\n", `not a shared folder's name`},
		"ftp security share":          {"synology_fileservice_ftp_security", "  anonymous_root_share = \"a/b\"\n", `not a shared folder's name`},
		"dfs folder":                  {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "s", name = "l", server = "h", share = "x", enabled = true }]`, `absolute, clean path`},
		"dfs name":                    {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "/s", name = "._l", server = "h", share = "x", enabled = true }]`, `link name "._l" is not valid`},
		"dfs server":                  {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "/s", name = "l", server = "localhost", share = "x", enabled = true }]`, `cannot point at DSM itself`},
		"dfs share":                   {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "/s", name = "l", server = "h", share = "a/b", enabled = true }]`, `without slashes`},
		"transfer log all operations": {"synology_fileservice_transfer_log", "  smb_operations = { read = true }\n", `are required`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps: []resource.TestStep{{
					Config:      config(f, tc.typ, tc.body),
					PlanOnly:    true,
					ExpectError: regexp.MustCompile(tc.want),
				}},
			})
		})
	}
}

// Refusals found at apply, before anything is written.
func TestSettingsApplyRefusals(t *testing.T) {
	t.Parallel()

	share := func(name string) func(f *dsmfake.Fake) {
		return func(f *dsmfake.Fake) {
			f.Shares = append(f.Shares, map[string]any{"name": name, "vol_path": "/volume1", "uuid": "u-" + name})
		}
	}

	cases := map[string]struct {
		typ, body, api string
		setup          func(f *dsmfake.Fake)
		want           string
	}{
		"nfs 4.1 unsupported": {
			"synology_fileservice_nfs", "  max_protocol = \"nfs4.1\"\n", apiNFS,
			func(f *dsmfake.Fake) { f.SetFileServiceSetting(apiNFS, "support_minor_ver", 0) },
			`supports NFS up to nfs4; max_protocol nfs4.1`,
		},
		"time machine smb prerequisites": {
			"synology_fileservice_time_machine", "  smb_enabled = true\n", apiTimeMachine, nil,
			`needs these synology_fileservice_smb settings:\s+durable_handles = true`,
		},
		"time machine unlisted share": {
			"synology_fileservice_time_machine", "  shares = [\"tfacc-b\"]\n", apiTimeMachine,
			func(f *dsmfake.Fake) {
				share("tfacc-a")(f)
				share("tfacc-b")(f)
				f.SetFileServiceSetting(apiTimeMachine, "time_machine_shares", []any{"tfacc-a"})
			},
			`already offers Time Machine on tfacc-a`,
		},
		"time machine missing share": {
			"synology_fileservice_time_machine", "  shares = [\"tfacc-missing\"]\n", apiTimeMachine, nil,
			`no shared folder named "tfacc-missing"`,
		},
		"ftp anonymous share": {
			"synology_fileservice_ftp_security", "  anonymous_root_share = \"tfacc-missing\"\n", apiFTPSecurity, nil,
			`cannot be confined to "tfacc-missing"`,
		},
		"tftp missing folder": {
			"synology_fileservice_tftp", "  enabled = true\n  root_folder = \"/tfacc-t/missing\"\n", apiTFTP, share("tfacc-t"),
			`DSM error 6013`,
		},
		"dfs links on create": {
			"synology_fileservice_smb_dfs_links", "  links = []\n", apiMSDFS,
			func(f *dsmfake.Fake) {
				f.SetFileServiceSetting(apiMSDFS, "rules", []any{map[string]any{"enabled": true, "link_name": "l", "link_to": "/s", "source_folder": `\\h\s`}})
			},
			`DSM already has DFS links /s/l`,
		},
		"ftp share not offered": {
			"synology_fileservice_ftp_security", "  anonymous_root_share = \"tfacc-new\"\n", apiFTPSecurity, share("tfacc-new"),
			`cannot be confined to "tfacc-new"`,
		},
		"chroot rules on create": {
			"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n", apiFTPChroot,
			func(f *dsmfake.Fake) { f.AddFTPChrootRule("group", "users", "/home") },
			`chroot rules for group users`,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.setup != nil {
				tc.setup(f)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: config(f, tc.typ, tc.body), ExpectError: regexp.MustCompile(tc.want)}},
			})

			method := tc.api + ".set"
			if tc.api == apiFTPChroot {
				method = tc.api + ".save"
			}

			wantSets := 0
			if tc.api == apiTFTP {
				// DSM refuses this one itself.
				wantSets = 1
			}

			if n := f.Calls(method); n != wantSets {
				t.Errorf("%d %s calls, want %d", n, method, wantSets)
			}
		})
	}
}

func TestFTPChrootRules(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	const typ = "synology_fileservice_ftp_chroot_rules"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             chrootHolds(f, "group:users:/tfacc-ftp", "user:tfacc-u:/home"),
		Steps: []resource.TestStep{
			{
				Config: config(f, typ, "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					chrootHolds(f, "user:tfacc-u:/home"),
					resource.TestCheckResourceAttr(typ+".test", "rules.0.user", "tfacc-u"),
				),
			},
			{ResourceName: typ + ".test", ImportState: true, ImportStateId: "ftp_chroot_rules", ImportStateVerify: true},
			{
				// Order matters: the new rule goes first.
				Config: config(f, typ, "  rules = [{ group = \"users\", root = \"tfacc-ftp\" }, { user = \"tfacc-u\", root = \"home\" }]\n"),
				Check:  chrootHolds(f, "group:users:/tfacc-ftp", "user:tfacc-u:/home"),
			},
			{
				Config: config(f, typ, "  rules = [{ group = \"users\", root = \"tfacc-ftp\" }, { user = \"tfacc-u\", root = \"home\" }]\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
				},
			},
		},
	})
}

// With the write guard on, settings writes need SYNOLOGY_ACC_WRITE_SETTINGS,
// and names and paths they carry still need the prefix.
func TestSettingsWriteGuard(t *testing.T) {
	t.Parallel()

	settings := []string{provider.EnvAccWritePrefix, acctest.Prefix, provider.EnvAccWriteSettings, "1"}

	cases := map[string]struct {
		typ, body, method string
		env               []string
		want              string
	}{
		"settings not allowed": {"synology_fileservice_afp", "  apply_default_umask = true\n", apiAFP + ".set",
			[]string{provider.EnvAccWritePrefix, acctest.Prefix}, `settings\s+writes\s+are\s+not\s+allowed`},
		"time machine share": {"synology_fileservice_time_machine", "  shares = [\"media\"]\n", apiTimeMachine + ".set",
			settings, `target\s+"media"\s+does\s+not\s+start\s+with`},
		"chroot path": {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"tfacc-u\", root = \"media\" }]\n", apiFTPChroot + ".save",
			settings, `path\s+"/media"\s+does\s+not\s+start\s+with`},
		"chroot user": {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"admin\", root = \"home\" }]\n", apiFTPChroot + ".save",
			settings, `target\s+"admin"\s+does\s+not\s+start\s+with`},
		"tftp root": {"synology_fileservice_tftp", "  root_folder = \"/media/boot\"\n", apiTFTP + ".set",
			settings, `target\s+"media/boot"\s+does\s+not\s+start\s+with`},
		"ftp anonymous share": {"synology_fileservice_ftp_security", "  anonymous_root_share = \"media\"\n", apiFTPSecurity + ".set",
			settings, `target\s+"media"\s+does\s+not\s+start\s+with`},
		"dfs folder": {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "/media", name = "l", server = "h", share = "x", enabled = true }]`,
			apiMSDFS + ".set", settings, `path\s+"/media"\s+does\s+not\s+start\s+with`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.Shares = append(f.Shares, map[string]any{"name": "media", "vol_path": "/volume1", "uuid": "u-media"})
			f.OfferFTPShare("media")
			f.AddFolder("/media/boot")

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f, tc.env...)),
				Steps:                    []resource.TestStep{{Config: config(f, tc.typ, tc.body), ExpectError: regexp.MustCompile(tc.want)}},
			})

			if n := f.Calls(tc.method); n != 0 {
				t.Errorf("%d %s calls reached DSM", n, tc.method)
			}
		})
	}
}

func tfpath(name string) tfjsonpath.Path { return tfjsonpath.New(name) }

func chrootHolds(f *dsmfake.Fake, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.FTPChrootRules(); !slices.Equal(got, want) {
			return fmt.Errorf("DSM's chroot rules are %v, want %v", got, want)
		}

		return nil
	}
}

// Values known only at apply, such as a user another resource creates, pass
// validation at plan time and are written at apply.
func TestSettingsUnknownAtPlan(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `
resource "synology_user" "u" {
  name                = "tfacc-u"
  password_wo         = "Tf#unknown-at-plan"
  password_wo_version = 1
  deletion_protection = false
}

resource "synology_fileservice_ftp_chroot_rules" "test" {
  rules = [{ user = synology_user.u.id, root = "tfacc-ftp" }]
}
`),
			Check: chrootHolds(f, "user:tfacc-u:/tfacc-ftp"),
		}},
	})
}
