package fileservice_test

import (
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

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
	// sentFirst are the keys the first apply's last set of api carries.
	api       string
	sentFirst []string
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
		afterSecond: []check{{apiFTPSecurity, "anonymous_chroot", false}, {apiFTPSecurity, "anonymous_chroot_share", ""}},
	},
	{
		typ: "synology_fileservice_time_machine", id: "time_machine", api: apiTimeMachine,
		setup: func(f *dsmfake.Fake) {
			f.Shares = append(f.Shares, map[string]any{"name": "tfacc-tm", "vol_path": "/volume1", "uuid": "u-tm"},
				map[string]any{"name": "tfacc-tm2", "vol_path": "/volume1", "uuid": "u-tm2"})
			f.SetFileServiceSetting(apiSMB, "enable_durable_handles", true)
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

// TestSettingsLifecycles runs every settings resource through create, a
// change, imports, an empty plan, and a destroy that leaves DSM as it is.
func TestSettingsLifecycles(t *testing.T) {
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
							sentIfSet(f, setMethod, tc.sentFirst),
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
						Check:  holdAll(f, tc.afterSecond),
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

// sentIfSet checks the keys of the latest set, unless the method is not set
// (transfer-log levels).
func sentIfSet(f *dsmfake.Fake, apiMethod string, want []string) resource.TestCheckFunc {
	if want == nil {
		return func(*terraform.State) error { return nil }
	}

	return sent(f, apiMethod, want...)
}
