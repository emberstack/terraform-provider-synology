package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	apiSMB         = "SYNO.Core.FileServ.SMB"
	apiNFS         = "SYNO.Core.FileServ.NFS"
	apiNFSAdvanced = "SYNO.Core.FileServ.NFS.AdvancedSetting"
	apiAFP         = "SYNO.Core.FileServ.AFP"
	apiFTP         = "SYNO.Core.FileServ.FTP"
	apiSFTP        = "SYNO.Core.FileServ.FTP.SFTP"
	apiFTPSecurity = "SYNO.Core.FileServ.FTP.Security"
	apiFTPChroot   = "SYNO.Core.FileServ.FTP.ChrootUser"
	apiRsync       = "SYNO.Backup.Service.NetworkBackup"
	apiWS          = "SYNO.Core.FileServ.ServiceDiscovery.WSTransfer"
	apiTimeMachine = "SYNO.Core.FileServ.ServiceDiscovery"
	apiTransferLog = "SYNO.Core.SyslogClient.FileTransfer"
	apiTFTP        = "SYNO.Core.TFTP"
	apiReflink     = "SYNO.Core.FileServ.ReflinkCopy"
	apiMSDFS       = "SYNO.Core.FileServ.SMB.MSDFS"

	// dfsTarget starts DSM's source_folder for the share on nas.example.com.
	dfsTarget = `\\nas.example.com\`
)

func config(f *dsmfake.Fake, typ, body string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("\nresource %q \"test\" {\n%s\n}\n", typ, body))
}

// holds checks a value in the fake's setting group.
func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.FileServiceSetting(api, key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func calls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(apiMethod); got != want {
			return fmt.Errorf("%d %s calls, want %d", got, apiMethod, want)
		}

		return nil
	}
}

// sent checks the parameter names of the latest request to apiMethod.
func sent(f *dsmfake.Fake, apiMethod string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		slices.Sort(want)
		if got := f.LastKeys(apiMethod); !slices.Equal(got, want) {
			return fmt.Errorf("the last %s sent %v, want %v", apiMethod, got, want)
		}

		return nil
	}
}

type check struct {
	api, key string
	want     any
}

func holdAll(f *dsmfake.Fake, checks []check) resource.TestCheckFunc {
	var fns []resource.TestCheckFunc
	for _, c := range checks {
		fns = append(fns, holds(f, c.api, c.key, c.want))
	}

	return resource.ComposeAggregateTestCheckFunc(fns...)
}

// settingsCase is the lifecycle of one settings resource: a first
// configuration, a change, and what DSM holds after each.
type settingsCase struct {
	typ, id       string
	setup         func(f *dsmfake.Fake)
	first, second string
	afterFirst    []check
	afterSecond   []check
	// sentFirst and sentSecond are the keys the last set of api carries after
	// each apply; nil is not checked.
	api                   string
	sentFirst, sentSecond []string
}

var settingsCases = []settingsCase{
	{
		typ: "synology_fileservice_smb", id: "smb", api: apiSMB,
		first:       "  directory_sort = true\n  veto_files_enabled = true\n  veto_files = \"/*.tfacc/\"\n",
		afterFirst:  []check{{apiSMB, "enable_dirsort", true}, {apiSMB, "enable_vetofile", true}, {apiSMB, "vetofile", "/*.tfacc/"}},
		sentFirst:   []string{"enable_dirsort", "enable_samba", "enable_vetofile", "vetofile"},
		second:      "  directory_sort = true\n  veto_files_enabled = true\n  veto_files = \"/*.tfacc/\"\n  delete_veto_files = true\n",
		afterSecond: []check{{apiSMB, "enable_delete_vetofiles", true}},
	},
	{
		typ: "synology_fileservice_nfs", id: "nfs", api: apiNFS,
		first:       "  enabled = true\n  max_protocol = \"nfs4.1\"\n",
		afterFirst:  []check{{apiNFS, "enable_nfs", true}, {apiNFS, "enable_nfs_v4", true}, {apiNFS, "enabled_minor_ver", 1}},
		sentFirst:   []string{"enable_nfs", "enable_nfs_v4", "enabled_minor_ver"},
		second:      "  enabled = true\n  max_protocol = \"nfs3\"\n",
		afterSecond: []check{{apiNFS, "enable_nfs_v4", false}, {apiNFS, "enabled_minor_ver", 0}},
	},
	{
		typ: "synology_fileservice_nfs_advanced", id: "nfs_advanced", api: apiNFSAdvanced,
		first: "  read_size = 32768\n  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 40002\n",
		afterFirst: []check{{apiNFS, "read_size", 32768}, {apiNFSAdvanced, "custom_port_enable", 1},
			{apiNFSAdvanced, "statd_port", 40001}, {apiNFSAdvanced, "nlm_port", 40002}},
		sentFirst:   []string{"custom_port_enable", "nfs_v4_domain", "nlm_port", "read_size", "statd_port", "unix_pri_enable", "write_size"},
		second:      "  read_size = 32768\n  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 40002\n  apply_default_umask = false\n",
		afterSecond: []check{{apiNFS, "unix_pri_enable", false}},
	},
	{
		typ: "synology_fileservice_afp", id: "afp", api: apiAFP,
		first:       "  enabled = true\n  apply_default_umask = true\n",
		afterFirst:  []check{{apiAFP, "enable_afp", true}, {apiAFP, "enable_umask", true}},
		sentFirst:   []string{"enable_afp", "enable_umask"},
		second:      "  enabled = true\n  apply_default_umask = true\n  quick_disconnect = true\n",
		afterSecond: []check{{apiAFP, "enable_disconnect_quick", true}},
	},
	{
		typ: "synology_fileservice_ftp", id: "ftp", api: apiFTP,
		first: "  enabled = true\n  port = 2121\n  custom_passive_ports = true\n  passive_port_min = 56000\n  passive_port_max = 56010\n  utf8_mode = \"forced\"\n",
		afterFirst: []check{{apiFTP, "enable_ftp", true}, {apiFTP, "portnum", 2121}, {apiFTP, "custom_port_range", true},
			{apiFTP, "custom_port", "56000:56010"}, {apiFTP, "utf8_mode", 2}},
		sentFirst:   []string{"custom_port", "custom_port_range", "enable_ftp", "enable_ftps", "portnum", "utf8_mode"},
		second:      "  enabled = true\n  port = 2121\n  custom_passive_ports = true\n  passive_port_min = 56000\n  passive_port_max = 56010\n  utf8_mode = \"forced\"\n  idle_timeout = 600\n",
		afterSecond: []check{{apiFTP, "timeout", 600}},
	},
	{
		typ: "synology_fileservice_sftp", id: "sftp", api: apiSFTP,
		first:       "  enabled = true\n",
		afterFirst:  []check{{apiSFTP, "enable", true}, {apiSFTP, "portnum", 22}},
		sentFirst:   []string{"enable", "portnum"},
		second:      "  enabled = false\n",
		afterSecond: []check{{apiSFTP, "enable", false}},
	},
	{
		typ: "synology_fileservice_rsync", id: "rsync", api: apiRsync,
		first:       "  enabled = true\n  accounts_enabled = true\n",
		afterFirst:  []check{{apiRsync, "enable", true}, {apiRsync, "enable_rsync_account", true}, {apiRsync, "rsync_sshd_port", "22"}},
		sentFirst:   []string{"enable", "enable_rsync_account"},
		second:      "  enabled = true\n  accounts_enabled = false\n",
		afterSecond: []check{{apiRsync, "enable_rsync_account", false}},
	},
	{
		typ: "synology_fileservice_ws_discovery", id: "ws_discovery", api: apiWS,
		first:       "  enabled = false\n",
		afterFirst:  []check{{apiWS, "enable_wstransfer", false}},
		sentFirst:   []string{"enable_wstransfer"},
		second:      "  enabled = true\n",
		afterSecond: []check{{apiWS, "enable_wstransfer", true}},
	},
	{
		typ: "synology_fileservice_reflink_copy", id: "reflink_copy", api: apiReflink,
		first:       "  enabled = true\n",
		afterFirst:  []check{{apiReflink, "reflink_copy_enable", true}},
		sentFirst:   []string{"reflink_copy_enable"},
		second:      "  enabled = false\n",
		afterSecond: []check{{apiReflink, "reflink_copy_enable", false}},
	},
	{
		typ: "synology_fileservice_transfer_log", id: "transfer_log", api: apiTransferLog,
		first:      "  ftp = true\n  tftp = true\n",
		afterFirst: []check{{apiTransferLog, "ftp", true}, {apiTransferLog, "tftp", true}, {apiTransferLog, "cifs", true}},
		sentFirst:  []string{"ftp", "tftp"},
		second: "  ftp = true\n  tftp = true\n  smb_operations = {\n    create = false\n    write = false\n    move = false\n" +
			"    delete = true\n    read = true\n    rename = true\n    permission_change = false\n  }\n",
		afterSecond: []check{{"levels", "read", "1"}, {"levels", "delete", "1"}, {"levels", "create", "0"}},
	},
	{
		typ: "synology_fileservice_tftp", id: "tftp", api: apiTFTP,
		setup: func(f *dsmfake.Fake) {
			f.Shares = append(f.Shares, map[string]any{"name": "tfacc-tftp", "vol_path": "/volume1", "uuid": "u-tftp"})
			f.AddFolder("/tfacc-tftp/boot")
		},
		first: "  enabled = true\n  root_folder = \"/tfacc-tftp/boot\"\n  permission = \"read_only\"\n" +
			"  allowed_clients_start = \"192.0.2.1\"\n  allowed_clients_end = \"192.0.2.50\"\n  timeout = 10\n",
		afterFirst: []check{{apiTFTP, "enable", true}, {apiTFTP, "root_path", "tfacc-tftp/boot"}, {apiTFTP, "startip", "192.0.2.1"},
			{apiTFTP, "endip", "192.0.2.50"}, {apiTFTP, "timeout", 10}, {apiTFTP, "permission", "r"}},
		sentFirst: []string{"enable", "endip", "root_path", "startip", "timeout"},
		second: "  enabled = false\n  root_folder = \"/tfacc-tftp/boot\"\n  permission = \"read_only\"\n" +
			"  allowed_clients_start = \"192.0.2.1\"\n  allowed_clients_end = \"192.0.2.50\"\n  timeout = 10\n",
		afterSecond: []check{{apiTFTP, "enable", false}, {apiTFTP, "root_path", "tfacc-tftp/boot"}},
	},
	{
		typ: "synology_fileservice_ftp_security", id: "ftp_security", api: apiFTPSecurity,
		setup: func(f *dsmfake.Fake) {
			f.Shares = append(f.Shares, map[string]any{"name": "tfacc-ftp", "vol_path": "/volume1", "uuid": "u-ftp"})
			f.OfferFTPShare("tfacc-ftp")
		},
		first: "  anonymous = true\n  anonymous_root_share = \"tfacc-ftp\"\n  chroot_users = true\n",
		afterFirst: []check{{apiFTPSecurity, "anonymous", true}, {apiFTPSecurity, "anonymous_chroot", true},
			{apiFTPSecurity, "anonymous_chroot_share", "tfacc-ftp"}, {apiFTPSecurity, "user_chroot", true}},
		sentFirst:   []string{"anonymous", "anonymous_chroot", "anonymous_chroot_share", "user_chroot"},
		second:      "  anonymous = true\n  anonymous_root_share = \"\"\n  chroot_users = true\n",
		afterSecond: []check{{apiFTPSecurity, "anonymous_chroot", false}},
		sentSecond:  []string{"anonymous_chroot"},
	},
	{
		typ: "synology_fileservice_time_machine", id: "time_machine", api: apiTimeMachine,
		setup: func(f *dsmfake.Fake) {
			f.Shares = append(f.Shares, map[string]any{"name": "tfacc-tm", "vol_path": "/volume1", "uuid": "u-tm"},
				map[string]any{"name": "tfacc-tm2", "vol_path": "/volume1", "uuid": "u-tm2"})
		},
		first:       "  smb_enabled = true\n  shares = [\"tfacc-tm\"]\n",
		afterFirst:  []check{{apiTimeMachine, "enable_smb_time_machine", true}, {apiTimeMachine, "time_machine_shares", []any{"tfacc-tm"}}},
		sentFirst:   []string{"enable_smb_time_machine", "time_machine_shares"},
		second:      "  smb_enabled = true\n  shares = [\"tfacc-tm2\", \"tfacc-tm\"]\n",
		afterSecond: []check{{apiTimeMachine, "time_machine_shares", []any{"tfacc-tm", "tfacc-tm2"}}},
	},
	{
		typ: "synology_fileservice_smb_dfs_links", id: "smb_dfs_links", api: apiMSDFS,
		first: `  links = [{ folder = "/tfacc-dfs", name = "tfacc-link", server = "nas.example.com", share = "tfacc", enabled = true }]`,
		afterFirst: []check{{apiMSDFS, "rules", []any{map[string]any{"enabled": true, "link_name": "tfacc-link", "link_to": "/tfacc-dfs",
			"source_folder": dfsTarget + `tfacc`}}}},
		sentFirst: []string{"rules"},
		second: `  links = [{ folder = "/tfacc-dfs", name = "tfacc-link", server = "nas.example.com", share = "tfacc", enabled = false },
    { folder = "/tfacc-dfs", name = "tfacc-b", server = "nas.example.com", share = "other", enabled = true }]`,
		afterSecond: []check{{apiMSDFS, "rules", []any{
			map[string]any{"enabled": false, "link_name": "tfacc-link", "link_to": "/tfacc-dfs", "source_folder": dfsTarget + `tfacc`},
			map[string]any{"enabled": true, "link_name": "tfacc-b", "link_to": "/tfacc-dfs", "source_folder": dfsTarget + `other`},
		}}},
	},
}

// TestFileServiceSettingsLifecycles runs every settings resource through create, a
// change, imports, an empty plan, and a destroy that leaves DSM as it is.
func TestFileServiceSettingsLifecycles(t *testing.T) {
	t.Parallel()

	for _, tc := range settingsCases {
		t.Run(tc.typ, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			if tc.setup != nil {
				tc.setup(f)
			}

			address := tc.typ + ".test"
			setMethod := tc.api + ".set"

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				CheckDestroy:             holdAll(f, tc.afterSecond),
				Steps: []resource.TestStep{
					{
						Config: config(f, tc.typ, tc.first),
						Check: resource.ComposeAggregateTestCheckFunc(
							resource.TestCheckResourceAttr(address, "id", tc.id),
							holdAll(f, tc.afterFirst),
							sent(f, setMethod, tc.sentFirst...),
						),
					},
					{
						Config: config(f, tc.typ, tc.first),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
					{ResourceName: address, ImportState: true, ImportStateId: tc.id, ImportStateVerify: true},
					{ResourceName: address, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
					{
						ResourceName: address, ImportState: true, ImportStateId: "other",
						ExpectError: regexp.MustCompile(`the\s+only\s+import\s+ID\s+is`),
					},
					{
						Config: config(f, tc.typ, tc.second),
						Check:  resource.ComposeAggregateTestCheckFunc(holdAll(f, tc.afterSecond), sentIfSet(f, setMethod, tc.sentSecond)),
					},
					{
						Config: config(f, tc.typ, tc.second),
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()},
						},
					},
				},
			})
		})
	}
}

// sentIfSet is sent, unless want is nil.
func sentIfSet(f *dsmfake.Fake, apiMethod string, want []string) resource.TestCheckFunc {
	if want == nil {
		return func(*terraform.State) error { return nil }
	}

	return sent(f, apiMethod, want...)
}

// A change in DSM to an unmanaged setting plans nothing; to a managed one,
// plans it back.
func TestFileServiceSettingsDrift(t *testing.T) {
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
func TestFileServiceSettingsNoChange(t *testing.T) {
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

func TestFileServiceSettingsWriteFailures(t *testing.T) {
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

// The second part's write failing, after the first succeeded, is reported;
// state follows DSM, and nothing is sent twice.
func TestFileServiceSettingsSecondPartFails(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(apiTransferLog+".set_level", 120)

	ops := "  smb_operations = {\n    create = true\n    write = true\n    move = true\n    delete = true\n    read = true\n" +
		"    rename = true\n    permission_change = true\n  }\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_fileservice_transfer_log", "  afp = true\n"+ops),
			ExpectError: regexp.MustCompile(`Writing DSM file transfer log settings`),
		}},
	})

	if f.FileServiceSetting(apiTransferLog, "afp") != true || f.FileServiceSetting("levels", "read") != "0" {
		t.Errorf("DSM afp %v, read level %v; want the first write applied and the second not",
			f.FileServiceSetting(apiTransferLog, "afp"), f.FileServiceSetting("levels", "read"))
	}

	if f.Calls(apiTransferLog+".set") != 1 || f.Calls(apiTransferLog+".set_level") != 1 {
		t.Errorf("a write was sent twice")
	}
}

// Invalid configurations stop the plan. One case for each kind of rule; the
// rules themselves are tested in settings_internal_test.go.
func TestFileServiceSettingsValidation(t *testing.T) {
	t.Parallel()

	cases := map[string]struct{ typ, body, want string }{
		"smb encryption":              {"synology_fileservice_smb", "  transport_encryption = \"required\"\n  max_protocol = \"smb2\"\n", `needs\s+max_protocol`},
		"smb veto pattern":            {"synology_fileservice_smb", "  veto_files = \"*.tmp\"\n", `patterns between slashes`},
		"nfs same ports":              {"synology_fileservice_nfs_advanced", "  statd_port = 40001\n  nlm_port = 40001\n", `must\s+differ`},
		"ftp reversed range":          {"synology_fileservice_ftp", "  passive_port_min = 56010\n  passive_port_max = 56000\n", `below\s+passive_port_min`},
		"ftp timeout":                 {"synology_fileservice_ftp", "  idle_timeout = 0\n", `between 1 and 7200`},
		"tftp permission":             {"synology_fileservice_tftp", "  permission = \"r\"\n", `is not one of`},
		"time machine share path":     {"synology_fileservice_time_machine", "  shares = [\"a/b\"]\n", `not a shared folder's name`},
		"chroot root":                 {"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"u\", root = \"/s\" }]\n", `is not\s+home`},
		"dfs name":                    {"synology_fileservice_smb_dfs_links", `  links = [{ folder = "/s", name = "._l", server = "h", share = "x", enabled = true }]`, `link name "._l" is not valid`},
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
func TestFileServiceSettingsApplyRefusals(t *testing.T) {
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
		"time machine unlisted share": {
			"synology_fileservice_time_machine", "  shares = [\"tfacc-b\"]\n", apiTimeMachine,
			func(f *dsmfake.Fake) {
				share("tfacc-a")(f)
				share("tfacc-b")(f)
				f.SetFileServiceSetting(apiTimeMachine, "time_machine_shares", []any{"tfacc-a"})
			},
			`\(shares\)\s+already\s+hold\s+tfacc-a,`,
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
		"tftp without a root folder": {
			"synology_fileservice_tftp", "  enabled = true\n", apiTFTP, nil,
			`TFTP\s+cannot\s+run\s+without\s+a\s+root\s+folder,\s+and\s+DSM\s+has\s+none`,
		},
		"dfs links on create": {
			"synology_fileservice_smb_dfs_links", "  links = []\n", apiMSDFS,
			func(f *dsmfake.Fake) {
				f.SetFileServiceSetting(apiMSDFS, "rules", []any{map[string]any{"enabled": true, "link_name": "l", "link_to": "/s", "source_folder": `\\h\s`}})
			},
			`\(links\)\s+already\s+hold\s+/s/l,`,
		},
		"ftp share not offered": {
			"synology_fileservice_ftp_security", "  anonymous_root_share = \"tfacc-new\"\n", apiFTPSecurity, share("tfacc-new"),
			`cannot be confined to "tfacc-new"`,
		},
		"chroot rules on create": {
			"synology_fileservice_ftp_chroot_rules", "  rules = [{ user = \"tfacc-u\", root = \"home\" }]\n", apiFTPChroot,
			func(f *dsmfake.Fake) { f.AddFTPChrootRule("group", "users", "/home") },
			`\(rules\)\s+already\s+hold\s+group\s+users,`,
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
			if name == "tftp missing folder" {
				// DSM refuses this one itself.
				wantSets = 1
			}

			if n := f.Calls(method); n != wantSets {
				t.Errorf("%d %s calls, want %d", n, method, wantSets)
			}
		})
	}
}

// Values known only at apply, such as a user another resource creates, pass
// validation at plan time and are written at apply.
func TestFileServiceSettingsUnknownAtPlan(t *testing.T) {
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

// The same holds for the NFS custom ports and the SMB pairs: an unknown
// value does not trip a rule that needs it.
func TestFileServiceSettingsRulesUnknownAtPlan(t *testing.T) {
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

// DFS links and Time Machine shares share the engine: a link or share added
// after the plan stops the apply.
func TestFileServiceSettingsListChangedAfterPlan(t *testing.T) {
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
func TestFileServiceSettingsListNotWritten(t *testing.T) {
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

// With the write guard on, settings writes need SYNOLOGY_ACC_WRITE_SETTINGS,
// and names and paths they carry still need the prefix.
func TestFileServiceSettingsWriteGuard(t *testing.T) {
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
