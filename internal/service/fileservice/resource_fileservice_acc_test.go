package fileservice_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// snapshotGroup is one setting group an acceptance test changes: the keys it
// restores, and the keys every restore carries.
type snapshotGroup struct {
	group    dsmfileservice.Group
	writable []string
}

var (
	smbWritable = []string{
		"disable_shadow_copy", "disable_strict_allocate", "enable_access_based_share_enum", "enable_aio_read",
		"enable_delete_vetofiles", "enable_dirsort", "enable_durable_handles", "enable_enhance_log", "enable_fruit_locking",
		"enable_local_master_browser", "enable_mask", "enable_msdfs", "enable_multichannel", "enable_ntlmv1_auth", "enable_op_lock",
		"enable_perf_chart", "enable_reset_on_zero_vc", "enable_samba", "enable_server_signing", "enable_smb2_leases",
		"enable_smb3_directory_leasing", "enable_strict_sync", "enable_symlink", "enable_syno_catia", "enable_synotify",
		"enable_vetofile", "enable_widelink", "smb3_directory_leasing_scope", "smb_encrypt_transport", "smb_max_protocol",
		"smb_min_protocol", "syno_wildcard_search", "wins", "workgroup",
	}
	smbGroup         = snapshotGroup{dsmfileservice.SMB, smbWritable}
	nfsGroup         = snapshotGroup{dsmfileservice.NFS, []string{"enable_nfs", "enable_nfs_v4", "enabled_minor_ver"}}
	nfsAdvancedGroup = snapshotGroup{dsmfileservice.NFSAdvanced, []string{"custom_port_enable", "nfs_v4_domain", "nlm_port", "read_size", "statd_port", "unix_pri_enable", "write_size"}}
	afpGroup         = snapshotGroup{dsmfileservice.AFP, []string{"enable_afp", "enable_disconnect_quick", "enable_umask"}}
	ftpGroup         = snapshotGroup{dsmfileservice.FTP, []string{
		"custom_port", "custom_port_range", "enable_ascii", "enable_flow_ctrl", "enable_ftp", "enable_ftps", "enable_fxp",
		"max_conn_per_ip", "maxdownloadrate", "maxuploadrate", "modify_time_std", "portnum", "timeout", "use_ext_ip", "utf8_mode",
	}}
	sftpGroup        = snapshotGroup{dsmfileservice.SFTP, []string{"enable"}}
	rsyncGroup       = snapshotGroup{dsmfileservice.Rsync, []string{"enable", "enable_rsync_account"}}
	wsGroup          = snapshotGroup{dsmfileservice.WSDiscovery, []string{"enable_wstransfer"}}
	reflinkGroup     = snapshotGroup{dsmfileservice.ReflinkCopy, []string{"reflink_copy_enable"}}
	transferLogGroup = snapshotGroup{dsmfileservice.TransferLog, []string{"afp", "cifs", "ftp", "tftp"}}
	levelsGroup      = snapshotGroup{dsmfileservice.TransferLogLevels, []string{"create", "delete", "move", "permission change", "read", "rename", "write"}}
	timeMachineGroup = snapshotGroup{dsmfileservice.TimeMachine, []string{"enable_afp_time_machine", "enable_smb_time_machine", "time_machine_shares"}}
	ftpSecurityGroup = snapshotGroup{dsmfileservice.FTPSecurity, []string{"anonymous", "anonymous_chroot", "anonymous_chroot_share", "enable_umask", "user_chroot"}}
	chrootGroup      = snapshotGroup{dsmfileservice.FTPChroot, []string{"rules"}}
	dfsGroup         = snapshotGroup{dsmfileservice.MSDFS, []string{"rules"}}
	// DSM never clears the TFTP root folder, so it is not restored.
	tftpGroup = snapshotGroup{dsmfileservice.TFTP, []string{"enable", "endip", "permission", "startip", "timeout"}}
)

// restoreAlways are the keys a restore of these APIs always carries.
var restoreAlways = map[string][]string{
	dsmfileservice.APISMB:         {"enable_samba"},
	dsmfileservice.APINFS:         {"enable_nfs"},
	dsmfileservice.APIAFP:         {"enable_afp"},
	dsmfileservice.APIFTP:         {"enable_ftp", "enable_ftps"},
	dsmfileservice.APISFTP:        {"enable"},
	dsmfileservice.APIRsync:       {"enable", "enable_rsync_account"},
	dsmfileservice.APINFSAdvanced: {"custom_port_enable", "nlm_port", "nfs_v4_domain", "read_size", "statd_port", "unix_pri_enable", "write_size"},
}

// readGroup reads the writable keys of g as JSON text.
func readGroup(ctx context.Context, c *client.Client, g snapshotGroup) (map[string]string, error) {
	o, err := dsmfileservice.Get(ctx, c, g.group)
	if err != nil {
		return nil, err
	}

	out := map[string]string{}

	for _, k := range g.writable {
		raw, ok := o[k]
		if !ok {
			continue
		}

		var b bytes.Buffer
		if err := json.Compact(&b, raw); err != nil {
			return nil, err
		}

		out[k] = b.String()
	}

	if g.group.Get.Name == "load" {
		// Chroot rules come back with path_exist; restore sends them without.
		var rules []map[string]any
		if err := json.Unmarshal([]byte(out["rules"]), &rules); err != nil {
			return nil, err
		}

		for _, r := range rules {
			delete(r, "path_exist")
		}

		raw, _ := json.Marshal(rules)
		out["rules"] = string(raw)
	}

	return out, nil
}

// snapshot reads groups before the test and restores them after it, before
// the sweeps.
func snapshot(t *testing.T, c *client.Client, groups ...snapshotGroup) {
	t.Helper()

	for _, g := range groups {
		acctest.SettingsSnapshot(t,
			func(ctx context.Context) (map[string]string, error) { return readGroup(ctx, c, g) },
			func(ctx context.Context, before map[string]string) error {
				// Like the provider, send what differs and the keys DSM
				// wants with every write: DSM refuses some whole-group
				// writes it would take key by key.
				now, err := readGroup(ctx, c, g)
				if err != nil {
					return err
				}

				p := map[string]any{}
				for k, v := range before {
					// Levels are kept as sent: all of them go back.
					if now[k] != v || slices.Contains(restoreAlways[g.group.Get.API], k) || g.group.Get.Name == "get_level" {
						p[k] = json.RawMessage(v)
					}
				}

				if len(p) == 0 {
					return nil
				}

				switch {
				case g.group.Get.Name == "get_level":
					p = map[string]any{"loglevel": p}
				case g.group.Get.API == dsmfileservice.APINFSAdvanced:
					// DSM reads the flag as 0 or 1 and takes a boolean.
					p["custom_port_enable"] = before["custom_port_enable"] == "1" || before["custom_port_enable"] == "true"
				case g.group.Get.API == dsmfileservice.APISFTP:
					// As the provider does: the port DSM has goes with
					// every write, so a restore never moves it.
					o, err := dsmfileservice.Get(ctx, c, g.group)
					if err != nil {
						return err
					}

					if raw, ok := o["portnum"]; ok {
						p["portnum"] = raw
					}
				}

				return dsmfileservice.Set(ctx, c, g.group, p)
			})
	}
}

// skipForeignValue skips a test whose setting group holds a value the test
// could not restore: the client writes only names with the write prefix.
// The value itself is not printed; it may name a consumer's shared folder.
func skipForeignValue(t *testing.T, c *client.Client, g dsmfileservice.Group, key string) {
	t.Helper()

	o, err := dsmfileservice.Get(context.Background(), c, g)
	if err != nil {
		t.Fatal(err)
	}

	if v := o.String(key); v != nil && *v != "" && !strings.HasPrefix(*v, acctest.Prefix) {
		t.Skipf("DSM's %s %s is set to a name without the %s prefix, which the test could not restore (the client refuses to write it). "+
			"Clear it on the test DSM to run this test.", g.Get.API, key, acctest.Prefix)
	}
}

// dsmShows checks a key of a setting group in DSM, as JSON text.
func dsmShows(c *client.Client, g dsmfileservice.Group, key, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		o, err := dsmfileservice.Get(context.Background(), c, g)
		if err != nil {
			return err
		}

		var have, wanted any

		raw, ok := o[key]
		if !ok || json.Unmarshal(raw, &have) != nil || json.Unmarshal([]byte(want), &wanted) != nil || !reflect.DeepEqual(have, wanted) {
			return fmt.Errorf("DSM %s %s = %s, want %s", g.Get.API, key, raw, want)
		}

		return nil
	}
}

// methodTerminal reads SSH's settings, which SFTP and rsync must not change.
var methodTerminal = client.Method{API: "SYNO.Core.Terminal", Name: "get", Versions: []int{3}, Format: client.FormatJSON, Kind: client.KindRead}

func sshSettings(ctx context.Context, c *client.Client) (string, error) {
	var data struct {
		Enable json.RawMessage `json:"enable_ssh"`
		Port   json.RawMessage `json:"ssh_port"`
	}

	if err := c.Call(ctx, methodTerminal, client.Params{}, &data); err != nil {
		return "", err
	}

	return string(data.Enable) + "/" + string(data.Port), nil
}

// sshUnchanged fails when SSH's enable flag or port differ from want.
func sshUnchanged(c *client.Client, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		got, err := sshSettings(context.Background(), c)
		if err != nil {
			return err
		}

		if got != want {
			return fmt.Errorf("SSH settings changed from %s to %s", want, got)
		}

		return nil
	}
}

type dsmCheck struct {
	group     dsmfileservice.Group
	key, want string
}

func dsmShowsAll(c *client.Client, checks []dsmCheck) resource.TestCheckFunc {
	var fns []resource.TestCheckFunc
	for _, d := range checks {
		fns = append(fns, dsmShows(c, d.group, d.key, d.want))
	}

	return resource.ComposeAggregateTestCheckFunc(fns...)
}

// accSettings runs a settings resource through create, import, a change and
// removal, which leaves DSM as it is; the snapshot restores DSM afterwards.
func accSettings(t *testing.T, c *client.Client, typ, id, extra, first, second string, afterFirst, afterSecond []dsmCheck, also ...resource.TestCheckFunc) {
	t.Helper()

	address := typ + ".test"
	cfg := func(body string) string {
		return acctest.LiveConfig(extra + fmt.Sprintf("\nresource %q \"test\" {\n%s\n}\n", typ, body))
	}

	checks := func(d []dsmCheck) resource.TestCheckFunc {
		return resource.ComposeAggregateTestCheckFunc(append([]resource.TestCheckFunc{dsmShowsAll(c, d)}, also...)...)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		// Removing the resource leaves DSM's settings as they are.
		CheckDestroy: checks(afterSecond),
		Steps: []resource.TestStep{
			{
				Config: cfg(first),
				Check:  resource.ComposeAggregateTestCheckFunc(resource.TestCheckResourceAttr(address, "id", id), checks(afterFirst)),
			},
			{ResourceName: address, ImportState: true, ImportStateId: id, ImportStateVerify: true},
			{Config: cfg(first), ResourceName: address, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{Config: cfg(second), Check: checks(afterSecond)},
			{
				Config:           cfg(second),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
			},
		},
	})
}

func TestAccFileServiceSMB(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, smbGroup)

	accSettings(t, c, "synology_fileservice_smb", "smb", "",
		"  directory_sort = true\n  veto_files_enabled = true\n  veto_files = \"/*.tfacc/\"\n",
		"  directory_sort = true\n  veto_files_enabled = true\n  veto_files = \"/*.tfacc/\"\n  delete_veto_files = true\n",
		[]dsmCheck{{dsmfileservice.SMB, "enable_dirsort", "true"}, {dsmfileservice.SMB, "vetofile", `"/*.tfacc/"`}},
		[]dsmCheck{{dsmfileservice.SMB, "enable_delete_vetofiles", "true"}, {dsmfileservice.SMB, "enable_vetofile", "true"}})
}

// TestAccFileServiceSMBCascade shows DSM's own changes in state: op locks off
// turns the leases off; turning them back on, with the scope, keeps the
// scope. (An update with the leases unmanaged is covered offline, by
// TestSMBCascade.)
func TestAccFileServiceSMBCascade(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, smbGroup)

	const address = "synology_fileservice_smb.test"

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: acctest.LiveConfig("resource \"synology_fileservice_smb\" \"test\" {\n  opportunistic_locking = false\n}\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(address, "smb2_leases", "false"),
					resource.TestCheckResourceAttr(address, "smb3_directory_leasing", "false"),
				),
			},
			{
				Config: acctest.LiveConfig("resource \"synology_fileservice_smb\" \"test\" {\n  opportunistic_locking = true\n  smb2_leases = true\n" +
					"  smb3_directory_leasing = true\n  smb3_directory_leasing_scope = \"home_only\"\n}\n"),
				Check: dsmShows(c, dsmfileservice.SMB, "smb3_directory_leasing_scope", `"home_only"`),
			},
		},
	})
}

func TestAccFileServiceNFS(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, nfsGroup)

	accSettings(t, c, "synology_fileservice_nfs", "nfs", "",
		"  enabled = true\n  max_protocol = \"nfs4.1\"\n",
		"  enabled = true\n  max_protocol = \"nfs3\"\n",
		[]dsmCheck{{dsmfileservice.NFS, "enable_nfs", "true"}, {dsmfileservice.NFS, "enable_nfs_v4", "true"}, {dsmfileservice.NFS, "enabled_minor_ver", "1"}},
		[]dsmCheck{{dsmfileservice.NFS, "enable_nfs_v4", "false"}})
}

func TestAccFileServiceNFSAdvanced(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, nfsAdvancedGroup)

	accSettings(t, c, "synology_fileservice_nfs_advanced", "nfs_advanced", "",
		"  read_size = 32768\n  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 40002\n",
		"  read_size = 32768\n  custom_ports_enabled = true\n  statd_port = 40001\n  nlm_port = 40002\n  apply_default_umask = false\n",
		[]dsmCheck{{dsmfileservice.NFSAdvanced, "read_size", "32768"}, {dsmfileservice.NFSAdvanced, "statd_port", "40001"}, {dsmfileservice.NFSAdvanced, "nlm_port", "40002"}},
		[]dsmCheck{{dsmfileservice.NFSAdvanced, "unix_pri_enable", "false"}, {dsmfileservice.NFS, "enable_nfs", "false"}})
}

func TestAccFileServiceAFP(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, afpGroup)

	accSettings(t, c, "synology_fileservice_afp", "afp", "",
		"  enabled = true\n  apply_default_umask = true\n",
		"  enabled = true\n  apply_default_umask = true\n  quick_disconnect = true\n",
		[]dsmCheck{{dsmfileservice.AFP, "enable_afp", "true"}, {dsmfileservice.AFP, "enable_umask", "true"}},
		[]dsmCheck{{dsmfileservice.AFP, "enable_disconnect_quick", "true"}})
}

func TestAccFileServiceFTP(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, ftpGroup)

	base := "  enabled = true\n  port = 2121\n  custom_passive_ports = true\n  passive_port_min = 56000\n  passive_port_max = 56010\n  utf8_mode = \"forced\"\n" +
		"  max_connections_per_ip = 5\n  bandwidth_limit_enabled = true\n  max_upload_rate = 100\n"

	accSettings(t, c, "synology_fileservice_ftp", "ftp", "",
		base, base+"  idle_timeout = 600\n",
		[]dsmCheck{{dsmfileservice.FTP, "enable_ftp", "true"}, {dsmfileservice.FTP, "portnum", "2121"}, {dsmfileservice.FTP, "custom_port", `"56000:56010"`},
			{dsmfileservice.FTP, "utf8_mode", "2"}, {dsmfileservice.FTP, "max_conn_per_ip", "5"}, {dsmfileservice.FTP, "maxuploadrate", "100"}},
		[]dsmCheck{{dsmfileservice.FTP, "timeout", "600"}})
}

func TestAccFileServiceSFTP(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, sftpGroup)

	ssh, err := sshSettings(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	accSettings(t, c, "synology_fileservice_sftp", "sftp", "",
		"  enabled = true\n", "  enabled = false\n",
		[]dsmCheck{{dsmfileservice.SFTP, "enable", "true"}},
		[]dsmCheck{{dsmfileservice.SFTP, "enable", "false"}},
		sshUnchanged(c, ssh))
}

func TestAccFileServiceRsync(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, rsyncGroup)

	ssh, err := sshSettings(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}

	accSettings(t, c, "synology_fileservice_rsync", "rsync", "",
		"  enabled = true\n  accounts_enabled = true\n", "  enabled = true\n  accounts_enabled = false\n",
		[]dsmCheck{{dsmfileservice.Rsync, "enable", "true"}, {dsmfileservice.Rsync, "enable_rsync_account", "true"}},
		[]dsmCheck{{dsmfileservice.Rsync, "enable_rsync_account", "false"}},
		sshUnchanged(c, ssh))
}

func TestAccFileServiceWSDiscovery(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, wsGroup)

	accSettings(t, c, "synology_fileservice_ws_discovery", "ws_discovery", "",
		"  enabled = false\n", "  enabled = true\n",
		[]dsmCheck{{dsmfileservice.WSDiscovery, "enable_wstransfer", "false"}},
		[]dsmCheck{{dsmfileservice.WSDiscovery, "enable_wstransfer", "true"}})
}

func TestAccFileServiceReflinkCopy(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, reflinkGroup)

	accSettings(t, c, "synology_fileservice_reflink_copy", "reflink_copy", "",
		"  enabled = true\n", "  enabled = false\n",
		[]dsmCheck{{dsmfileservice.ReflinkCopy, "reflink_copy_enable", "true"}},
		[]dsmCheck{{dsmfileservice.ReflinkCopy, "reflink_copy_enable", "false"}})
}

func TestAccFileServiceTransferLog(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, _ := acctest.Setup(t)
	snapshot(t, c, transferLogGroup, levelsGroup)

	ops := "  smb_operations = {\n    create = false\n    write = false\n    move = false\n    delete = true\n    read = true\n" +
		"    rename = true\n    permission_change = false\n  }\n"

	accSettings(t, c, "synology_fileservice_transfer_log", "transfer_log", "",
		"  ftp = true\n  tftp = true\n", "  ftp = true\n  tftp = true\n"+ops,
		[]dsmCheck{{dsmfileservice.TransferLog, "ftp", "true"}, {dsmfileservice.TransferLog, "tftp", "true"}},
		[]dsmCheck{{dsmfileservice.TransferLogLevels, "read", `"1"`}})
}

// shareFixture creates a tfacc- shared folder, and folders in it, outside
// Terraform; the shared-folder sweep removes them.
func shareFixture(t *testing.T, c *client.Client, name string, folders ...string) {
	t.Helper()

	ctx := context.Background()
	if err := dsmshare.Create(ctx, c, name, dsmshare.Settings{Volume: acctest.ShareVolume(t, c)}); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}

	for _, f := range folders {
		if err := filestation.CreateFolder(ctx, c, "/"+name+"/"+f, false); err != nil {
			t.Fatalf("create folder: %v", err)
		}
	}
}

func userFixture(t *testing.T, c *client.Client, name string) {
	t.Helper()

	if err := dsmuser.Create(context.Background(), c, name, client.NewSecret("Tf#"+acctest.Token(t)+acctest.Token(t)), "", ""); err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
}

func TestAccFileServiceTFTP(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, token := acctest.Setup(t, acctest.Shares)
	// The root folder is not restored: DSM never clears it.
	skipForeignValue(t, c, dsmfileservice.TFTP, "root_path")
	snapshot(t, c, tftpGroup)

	share := acctest.Prefix + token
	shareFixture(t, c, share, "boot")

	body := fmt.Sprintf("  root_folder = %q\n  permission = \"read_only\"\n  allowed_clients_start = \"192.0.2.1\"\n"+
		"  allowed_clients_end = \"192.0.2.50\"\n  timeout = 10\n", "/"+share+"/boot")

	accSettings(t, c, "synology_fileservice_tftp", "tftp", "",
		"  enabled = true\n"+body, "  enabled = false\n"+body,
		[]dsmCheck{{dsmfileservice.TFTP, "enable", "true"}, {dsmfileservice.TFTP, "root_path", fmt.Sprintf("%q", share+"/boot")}, {dsmfileservice.TFTP, "timeout", "10"}},
		[]dsmCheck{{dsmfileservice.TFTP, "enable", "false"}})
}

func TestAccFileServiceTimeMachine(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, token := acctest.Setup(t, acctest.Shares)
	// Time Machine is restored first, before the shared folder goes.
	snapshot(t, c, smbGroup, timeMachineGroup)

	share := acctest.Prefix + token
	shareFixture(t, c, share)

	smb := "resource \"synology_fileservice_smb\" \"tm\" {\n  durable_handles = true\n  opportunistic_locking = true\n  smb2_leases = true\n  max_protocol = \"smb3\"\n}\n"

	accSettings(t, c, "synology_fileservice_time_machine", "time_machine", smb,
		fmt.Sprintf("  smb_enabled = true\n  shares = [%q]\n  depends_on = [synology_fileservice_smb.tm]\n", share),
		"  smb_enabled = false\n  shares = []\n  depends_on = [synology_fileservice_smb.tm]\n",
		[]dsmCheck{{dsmfileservice.TimeMachine, "enable_smb_time_machine", "true"}, {dsmfileservice.TimeMachine, "time_machine_shares", fmt.Sprintf("[%q]", share)}},
		[]dsmCheck{{dsmfileservice.TimeMachine, "enable_smb_time_machine", "false"}, {dsmfileservice.TimeMachine, "time_machine_shares", "[]"}})
}

// TestAccFileServiceFTPSecurity turns anonymous FTP on and off (FTP itself
// stays as it is, off on the test DSM), and proves that the provider refuses
// a shared folder DSM does not offer for anonymous FTP, as a new one is not.
func TestAccFileServiceFTPSecurity(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, token := acctest.Setup(t, acctest.Shares)
	skipForeignValue(t, c, dsmfileservice.FTPSecurity, "anonymous_chroot_share")
	snapshot(t, c, ftpSecurityGroup)

	share := acctest.Prefix + token
	shareFixture(t, c, share)

	accSettings(t, c, "synology_fileservice_ftp_security", "ftp_security", "",
		"  anonymous = true\n  anonymous_root_share = \"\"\n  chroot_users = true\n",
		"  anonymous = false\n  anonymous_root_share = \"\"\n  chroot_users = true\n  apply_default_umask = true\n",
		[]dsmCheck{{dsmfileservice.FTPSecurity, "anonymous", "true"}, {dsmfileservice.FTPSecurity, "anonymous_chroot", "false"}, {dsmfileservice.FTPSecurity, "user_chroot", "true"}},
		[]dsmCheck{{dsmfileservice.FTPSecurity, "anonymous", "false"}, {dsmfileservice.FTPSecurity, "enable_umask", "true"}})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{{
			Config:      acctest.LiveConfig(fmt.Sprintf("resource \"synology_fileservice_ftp_security\" \"test\" {\n  anonymous_root_share = %q\n}\n", share)),
			ExpectError: regexp.MustCompile(`does\s+not\s+offer\s+it\s+for\s+anonymous\s+FTP`),
		}},
	})
}

func TestAccFileServiceSMBDFSLinks(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, token := acctest.Setup(t, acctest.Shares)
	snapshot(t, c, dfsGroup)

	share := acctest.Prefix + token
	shareFixture(t, c, share, "dfs")
	folder := "/" + share + "/dfs"

	link := func(name, remote string, enabled bool) string {
		return fmt.Sprintf("{ folder = %q, name = %q, server = \"nas.example.com\", share = %q, enabled = %t }", folder, name, remote, enabled)
	}

	first := fmt.Sprintf("  links = [%s]\n", link("tfacc-a", "tfacc", true))
	second := fmt.Sprintf("  links = [%s, %s]\n", link("tfacc-a", "tfacc", false), link("tfacc-b", "other", true))

	firstRules := fmt.Sprintf(`[{"enabled":true,"link_name":"tfacc-a","link_to":%q,"source_folder":%q}]`, folder, dfsTarget+"tfacc")

	accSettings(t, c, "synology_fileservice_smb_dfs_links", "smb_dfs_links", "", first, second,
		[]dsmCheck{{dsmfileservice.MSDFS, "rules", firstRules}},
		[]dsmCheck{{dsmfileservice.MSDFS, "max_rules", "1024"}},
		dfsLinks(c))
}

// dfsLinks checks that DSM's DFS links are the ones in state.
func dfsLinks(c *client.Client) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		o, err := dsmfileservice.Get(context.Background(), c, dsmfileservice.MSDFS)
		if err != nil {
			return err
		}

		var rules []json.RawMessage
		if err := json.Unmarshal(o["rules"], &rules); err != nil {
			return err
		}

		rs, ok := s.RootModule().Resources["synology_fileservice_smb_dfs_links.test"]
		if !ok {
			// After the destroy: DSM keeps what it had.
			return nil
		}

		if want := rs.Primary.Attributes["links.#"]; fmt.Sprint(len(rules)) != want {
			return fmt.Errorf("DSM has %d DFS links, state %s", len(rules), want)
		}

		return nil
	}
}

func TestAccFileServiceFTPChrootRules(t *testing.T) {
	acctest.PreCheckSettings(t)
	c, token := acctest.Setup(t, acctest.Shares, acctest.Users, acctest.Groups)
	snapshot(t, c, chrootGroup)

	share, user, group := acctest.Prefix+token, acctest.Prefix+token+"-u", acctest.Prefix+token+"-g"
	shareFixture(t, c, share)
	userFixture(t, c, user)

	if err := dsmgroup.Create(context.Background(), c, group, ""); err != nil {
		t.Fatalf("create %s: %v", group, err)
	}

	rule := fmt.Sprintf("{ user = %q, root = %q }", user, share)

	accSettings(t, c, "synology_fileservice_ftp_chroot_rules", "ftp_chroot_rules", "",
		fmt.Sprintf("  rules = [%s]\n", rule),
		fmt.Sprintf("  rules = [{ group = %q, root = %q }, %s]\n", group, share, rule),
		[]dsmCheck{{dsmfileservice.FTPChroot, "total", "1"}},
		[]dsmCheck{{dsmfileservice.FTPChroot, "total", "2"}})
}

func TestAccFileServiceRsyncAccount(t *testing.T) {
	c, token := acctest.Setup(t, acctest.RsyncAccounts, acctest.Users)

	user := acctest.Prefix + token
	userFixture(t, c, user)

	cfg := func(version int) string {
		return acctest.LiveConfig(fmt.Sprintf("resource %q \"test\" {\n  user = %q\n  password_wo = \"Tf#%s-%d\"\n  password_wo_version = %d\n}\n",
			accountType, user, token, version, version))
	}

	listed := func(want bool) resource.TestCheckFunc {
		return func(*terraform.State) error {
			_, found, err := dsmfileservice.FindRsyncAccount(context.Background(), c, user)
			if err == nil && found != want {
				err = fmt.Errorf("rsync account of %s listed: %v, want %v", user, found, want)
			}

			return err
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		CheckDestroy:             listed(false),
		Steps: []resource.TestStep{
			{Config: cfg(1), Check: resource.ComposeAggregateTestCheckFunc(listed(true), resource.TestCheckResourceAttrSet(accountAddress, "uid"))},
			{
				ResourceName: accountAddress, ImportState: true, ImportStateId: user, ImportStateVerify: true,
				ImportStateVerifyIgnore: []string{"password_wo_version"},
			},
			{
				Config:       acctest.LiveConfig(fmt.Sprintf("resource %q \"test\" {\n  user = %q\n}\n", accountType, user)),
				ResourceName: accountAddress, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{Config: cfg(2), Check: resource.ComposeAggregateTestCheckFunc(listed(true), resource.TestCheckResourceAttr(accountAddress, "password_wo_version", "2"))},
		},
	})
}
