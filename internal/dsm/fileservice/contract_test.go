package fileservice_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// keep returns the current values of keys in o, so a write sends DSM what it
// has and changes nothing.
func keep(t *testing.T, o dsm.Object, keys ...string) map[string]any {
	t.Helper()

	out := map[string]any{}

	for _, k := range keys {
		raw, ok := o[k]
		if !ok {
			t.Fatalf("DSM's reply has no %s", k)
		}

		out[k] = raw
	}

	return out
}

// contract is how the file-service APIs answer the calls the provider makes,
// including the refusals it relies on. Every setting write sends DSM the
// values it already has, so the scenario changes no setting; the chroot rules
// and the rsync account it adds are removed again.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	current := map[string]dsm.Object{}

	for _, g := range fileservice.Groups {
		o, err := fileservice.Get(ctx, c, g)
		if err != nil {
			t.Fatalf("get %s.%s: %v", g.Get.API, g.Get.Name, err)
		}

		current[g.Get.API+"."+g.Get.Name] = o
	}

	set := func(g fileservice.Group, p map[string]any, code int) {
		t.Helper()

		if err := fileservice.Set(ctx, c, g, p); client.ErrorCode(err) != code || (code == 0 && err != nil) {
			t.Errorf("%s.%s answered %v, want code %d", g.Set.API, g.Set.Name, err, code)
		}
	}

	// write sends settings with the group's required keys, as the provider does.
	write := func(g fileservice.Group, changed map[string]any) {
		t.Helper()

		if err := fileservice.Write(ctx, c, g, current[g.Get.API+"."+g.Get.Name], changed); err != nil {
			t.Errorf("%s.%s answered %v", g.Set.API, g.Set.Name, err)
		}
	}

	smb := current[fileservice.APISMB+".get"]
	nfs := current[fileservice.APINFS+".get"]
	afp := current[fileservice.APIAFP+".get"]
	ftp := current[fileservice.APIFTP+".get"]
	tftp := current[fileservice.APITFTP+".get"]

	// SMB, NFS, AFP and FTP refuse a set without their enable flags.
	set(fileservice.SMB, keep(t, smb, "enable_dirsort"), fileservice.CodeSMBBadRequest)
	set(fileservice.NFS, keep(t, nfs, "enable_nfs_v4", "enabled_minor_ver"), fileservice.CodeNFSBadRequest)
	set(fileservice.AFP, keep(t, afp, "enable_umask"), fileservice.CodeAFPBadRequest)
	set(fileservice.FTP, keep(t, ftp, "timeout"), fileservice.CodeFTPBadRequest)

	// With them, any subset is taken.
	write(fileservice.SMB, keep(t, smb, "enable_dirsort", "smb3_directory_leasing_scope"))
	write(fileservice.NFS, keep(t, nfs, "enable_nfs_v4", "enabled_minor_ver"))
	// NFS advanced settings want the whole dialog, else 2301; NFS's own
	// enable_nfs, which DSM's page adds, is not needed. DSM reads
	// custom_port_enable as 0 or 1 and refuses it back as a number; the
	// provider sends a boolean. Ports read 0 while none is set, and 0 is
	// taken back.
	nfsAdvanced := current[fileservice.APINFSAdvanced+".get"]
	set(fileservice.NFSAdvanced, keep(t, nfsAdvanced, "read_size"), fileservice.CodeNFSBadRequest)

	advanced := keep(t, nfsAdvanced, "read_size", "write_size", "nfs_v4_domain", "unix_pri_enable", "statd_port", "nlm_port", "custom_port_enable")
	set(fileservice.NFSAdvanced, advanced, fileservice.CodeNFSBadRequest)

	write(fileservice.NFSAdvanced, keep(t, nfsAdvanced, "read_size"))
	write(fileservice.AFP, keep(t, afp, "enable_umask"))
	write(fileservice.FTP, keep(t, ftp, "timeout", "custom_port"))
	// Values DSM refuses, each with the service's own code.
	refused := func(g fileservice.Group, changed map[string]any, code int) {
		t.Helper()

		if err := fileservice.Write(ctx, c, g, current[g.Get.API+"."+g.Get.Name], changed); client.ErrorCode(err) != code {
			t.Errorf("%s.%s of %v answered %v, want code %d", g.Set.API, g.Set.Name, changed, err, code)
		}
	}
	refused(fileservice.SMB, map[string]any{"workgroup": "TFACCWORKGROUP16"}, fileservice.CodeSMBBadRequest)
	refused(fileservice.SMB, map[string]any{"wins": "wins.example.com"}, fileservice.CodeSMBBadRequest)
	refused(fileservice.SMB, keep(t, smb, "smb_min_protocol"), fileservice.CodeSMBProtocols)
	refused(fileservice.FTP, map[string]any{"timeout": 7201}, fileservice.CodeFTPBadTimeout)
	// What a run killed at the refusal below left: DSM refuses every other
	// change until it is turned off.
	if root := tftp.String("root_path"); (root == nil || *root == "") && dsmtest.True(tftp.Bool("enable")) {
		tftp["enable"] = json.RawMessage("false")
		set(fileservice.TFTP, map[string]any{"enable": false}, 0)
	}

	set(fileservice.TFTP, map[string]any{"startip": "tfacc"}, fileservice.CodeTFTPClientRange)
	// SFTP, as DSM's page does, gets the port with every write: the one DSM
	// has, so the listener never moves.
	write(fileservice.SFTP, keep(t, current[fileservice.APISFTP+".get"], "enable"))
	write(fileservice.Rsync, keep(t, current[fileservice.APIRsync+".get"], "enable"))
	set(fileservice.WSDiscovery, keep(t, current[fileservice.APIWSDiscovery+".get"], "enable_wstransfer"), 0)
	set(fileservice.TimeMachine, keep(t, current[fileservice.APIServiceDiscovery+".get"], "enable_smb_time_machine"), 0)
	set(fileservice.TimeMachine, map[string]any{"time_machine_shares": []string{dsmtest.Prefix + token + "-none"}}, fileservice.CodeTimeMachineNoShare)
	set(fileservice.TransferLog, keep(t, current[fileservice.APITransferLog+".get"], "ftp"), 0)
	set(fileservice.TFTP, keep(t, tftp, "timeout"), 0)

	// TFTP does not start without a root folder. DSM stores the flag all the
	// same, and then refuses every other change until it is turned off.
	if root := tftp.String("root_path"); root != nil && *root == "" && !dsmtest.True(tftp.Bool("enable")) {
		if err := fileservice.Set(ctx, c, fileservice.TFTP, map[string]any{"enable": true}); client.ErrorCode(err) != fileservice.CodeTFTPNoRoot {
			t.Errorf("enabling TFTP without a root folder answered %v, want code %d", err, fileservice.CodeTFTPNoRoot)
		}

		if o, err := fileservice.Get(ctx, c, fileservice.TFTP); err != nil || !dsmtest.True(o.Bool("enable")) {
			t.Errorf("after the refusal TFTP is on %v, %v; want the flag stored", dsmtest.True(o.Bool("enable")), err)
		}

		set(fileservice.TFTP, keep(t, tftp, "timeout"), fileservice.CodeTFTPNoRoot)
		set(fileservice.TFTP, keep(t, tftp, "enable"), 0)

		if o, err := fileservice.Get(ctx, c, fileservice.TFTP); err != nil || dsmtest.True(o.Bool("enable")) {
			t.Errorf("TFTP is still on after turning it off: %v", err)
		}
	}
	set(fileservice.ReflinkCopy, keep(t, current[fileservice.APIReflinkCopy+".get"], "reflink_copy_enable"), 0)
	set(fileservice.FTPSecurity, keep(t, current[fileservice.APIFTPSecurity+".get"], "user_chroot"), 0)

	levels := current[fileservice.APITransferLog+".get_level"]
	set(fileservice.TransferLogLevels, map[string]any{"loglevel": keep(t, levels, "create", "delete", "move", "permission change", "read", "rename", "write")}, 0)

	// Levels exist for SMB only.
	other := fileservice.TransferLogLevels
	other.Fixed = client.Params{"protocol": "afp"}

	if _, err := fileservice.Get(ctx, c, other); client.ErrorCode(err) != fileservice.CodeTransferLogProtocol {
		t.Errorf("get_level for afp answered %v, want code %d", err, fileservice.CodeTransferLogProtocol)
	}

	// TFTP refuses an empty root folder and one that does not exist. (A
	// leading slash, refused too, never passes the write guard.)
	shareName := dsmtest.Prefix + token + "-fs"
	for _, root := range []string{"", shareName + "/missing"} {
		set(fileservice.TFTP, map[string]any{"root_path": root}, fileservice.CodeTFTPRootPath)
	}

	// A shared folder and a user of the scenario's own.
	userName := dsmtest.Prefix + token + "-u"

	if err := share.Create(ctx, c, shareName, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := user.Create(ctx, c, userName, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	// DSM does not offer a new shared folder for anonymous FTP, and refuses
	// it as the anonymous root.
	if shares, err := fileservice.FTPShares(ctx, c); err != nil {
		t.Errorf("list_ftp_share: %v", err)
	} else if contains(shares, shareName) {
		t.Errorf("list_ftp_share = %v, with the new shared folder", shares)
	}

	set(fileservice.FTPSecurity, map[string]any{"anonymous_chroot": true, "anonymous_chroot_share": shareName}, fileservice.CodeFTPAnonymousShare)

	// DFS links: set replaces the list; DSM takes links without a domain.
	dfsBefore := current[fileservice.APIMSDFS+".get"]
	link := map[string]any{"enabled": true, "link_name": dsmtest.Prefix + "link", "link_to": "/" + shareName, "source_folder": `\\nas.example.com\tfacc`}
	set(fileservice.MSDFS, map[string]any{"rules": []map[string]any{link}}, 0)

	if o, err := fileservice.Get(ctx, c, fileservice.MSDFS); err != nil {
		t.Errorf("get DFS links: %v", err)
	} else {
		var rules []map[string]any
		if err := json.Unmarshal(o["rules"], &rules); err != nil || len(rules) != 1 || rules[0]["source_folder"] != link["source_folder"] || rules[0]["link_to"] != link["link_to"] {
			t.Errorf("DFS links after set = %s, %v", o["rules"], err)
		}
	}

	set(fileservice.MSDFS, keep(t, dfsBefore, "rules"), 0)

	// Chroot rules: save replaces the list; load adds path_exist.
	before := current[fileservice.APIFTPChroot+".load"]
	set(fileservice.FTPChroot, map[string]any{"rules": []map[string]any{{"type": "user", "name": userName, "path": "/" + shareName}}}, 0)

	if o, err := fileservice.Get(ctx, c, fileservice.FTPChroot); err != nil {
		t.Errorf("load: %v", err)
	} else {
		var rules []map[string]any
		if err := json.Unmarshal(o["rules"], &rules); err != nil || len(rules) != 1 || rules[0]["name"] != userName || rules[0]["path_exist"] != true {
			t.Errorf("load after save = %s, %v", o["rules"], err)
		}
	}

	set(fileservice.FTPChroot, map[string]any{"rules": restoreRules(t, before)}, 0)

	// Rsync accounts.
	if err := fileservice.CreateRsyncAccount(ctx, c, userName, client.NewSecret("Tf#"+token+"-rsync")); err != nil {
		t.Fatalf("create rsync account: %v", err)
	}

	if a, found, err := fileservice.FindRsyncAccount(ctx, c, userName); err != nil || !found || a.Description == nil {
		t.Errorf("find rsync account = %+v, %v, %v", a, found, err)
	}

	if err := fileservice.CreateRsyncAccount(ctx, c, userName, client.NewSecret("Tf#"+token+"-rsync")); client.ErrorCode(err) != fileservice.CodeRsyncAccountExists {
		t.Errorf("a second create answered %v, want code %d", err, fileservice.CodeRsyncAccountExists)
	}

	if err := fileservice.SetRsyncAccountPassword(ctx, c, userName, client.NewSecret("Tf#"+token+"-rsync2")); err != nil {
		t.Errorf("set rsync password: %v", err)
	}

	missing := dsmtest.Prefix + token + "-missing"
	if err := fileservice.CreateRsyncAccount(ctx, c, missing, client.NewSecret("Tf#"+token+"-rsync")); client.ErrorCode(err) != fileservice.CodeRsyncNoUser {
		t.Errorf("create for a missing user answered %v, want code %d", err, fileservice.CodeRsyncNoUser)
	}

	if err := fileservice.SetRsyncAccountPassword(ctx, c, missing, client.NewSecret("Tf#"+token+"-rsync")); client.ErrorCode(err) != fileservice.CodeRsyncNoUser {
		t.Errorf("set for a missing user answered %v, want code %d", err, fileservice.CodeRsyncNoUser)
	}

	if err := fileservice.DeleteRsyncAccount(ctx, c, userName); err != nil {
		t.Errorf("delete rsync account: %v", err)
	}

	if _, found, err := fileservice.FindRsyncAccount(ctx, c, userName); err != nil || found {
		t.Errorf("after delete, find = %v, %v", found, err)
	}

	if err := fileservice.DeleteRsyncAccount(ctx, c, userName); client.ErrorCode(err) != fileservice.CodeRsyncNoUser {
		t.Errorf("a second delete answered %v, want code %d", err, fileservice.CodeRsyncNoUser)
	}

	// Deleting the user deletes its account.
	if err := fileservice.CreateRsyncAccount(ctx, c, userName, client.NewSecret("Tf#"+token+"-rsync")); err != nil {
		t.Errorf("create rsync account again: %v", err)
	}

	if err := user.Delete(ctx, c, userName); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if _, found, err := fileservice.FindRsyncAccount(ctx, c, userName); err != nil || found {
		t.Errorf("after the user's delete, find = %v, %v", found, err)
	}

	if err := share.Delete(ctx, c, shareName); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}

	return false
}

// restoreRules returns the rules of a load reply as save takes them.
func restoreRules(t *testing.T, o dsm.Object) []map[string]any {
	t.Helper()

	var rules []map[string]any
	if err := json.Unmarshal(o["rules"], &rules); err != nil {
		t.Fatalf("rules: %v", err)
	}

	out := []map[string]any{}
	for _, r := range rules {
		out = append(out, map[string]any{"type": r["type"], "name": r["name"], "path": r["path"]})
	}

	return out
}

func TestFileServiceContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	// Only this family's methods: other families own other methods of
	// SYNO.Core.FileServ.*.
	var prefixes []string
	for _, m := range fileservice.Methods {
		prefixes = append(prefixes, m.API+"."+m.Name+".")
	}

	dsmtest.CheckShapes(t, recordings, prefixes...)
}

// listSnapshot keeps a list group (chroot rules, DFS links) and puts it
// back when the test ends, should the scenario stop before it restores it.
func listSnapshot(t *testing.T, c *client.Client, g fileservice.Group) {
	t.Helper()

	acctest.SettingsSnapshot(t,
		func(ctx context.Context) (string, error) {
			o, err := fileservice.Get(ctx, c, g)
			if err != nil {
				return "", err
			}

			var rules []map[string]any
			if err := json.Unmarshal(o["rules"], &rules); err != nil {
				return "", err
			}

			for _, r := range rules {
				delete(r, "path_exist")
			}

			raw, err := json.Marshal(rules)

			return string(raw), err
		},
		func(ctx context.Context, rules string) error {
			return fileservice.Set(ctx, c, g, map[string]any{"rules": json.RawMessage(rules)})
		})
}

func TestAccFileServiceContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t, acctest.RsyncAccounts, acctest.Users, acctest.Shares)
	listSnapshot(t, c, fileservice.FTPChroot)
	listSnapshot(t, c, fileservice.MSDFS)

	contract(t, c, token, acctest.ShareVolume(t, c))
}
