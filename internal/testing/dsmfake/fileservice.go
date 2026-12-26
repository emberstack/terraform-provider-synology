package dsmfake

import (
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// File services (Control Panel > File Services). Each setting group is a flat
// object seeded with what a fresh test DSM answered; set stores the keys it is
// sent and keeps the others, with DSM's refusals and the settings DSM changes
// by itself. Rsync accounts are a list of users' names.

// Codes DSM answers the file-service APIs with.
const (
	codeFTPBadRequest     = 1901
	codeFTPBadTimeout     = 1902
	codeFTPAnonymousShare = 1905
	codeSMBBadRequest     = 2001
	codeSMBProtocols      = 2002
	codeAFPBadRequest     = 2101
	codeNFSBadRequest     = 2301
	codeTFTPNoRoot        = 6006
	codeTFTPClientRange   = 6012
	codeTFTPRootPath      = 6013
	codeLogProtocol       = 5001
	codeRsyncNoUser       = 6705
	codeRsyncExists       = 6706
)

const (
	fsSMB         = "SYNO.Core.FileServ.SMB"
	fsNFS         = "SYNO.Core.FileServ.NFS"
	fsNFSAdvanced = "SYNO.Core.FileServ.NFS.AdvancedSetting"
	fsAFP         = "SYNO.Core.FileServ.AFP"
	fsFTP         = "SYNO.Core.FileServ.FTP"
	fsSFTP        = "SYNO.Core.FileServ.FTP.SFTP"
	fsFTPSecurity = "SYNO.Core.FileServ.FTP.Security"
	fsFTPChroot   = "SYNO.Core.FileServ.FTP.ChrootUser"
	fsRsync       = "SYNO.Backup.Service.NetworkBackup"
	fsRsyncAcct   = "SYNO.Core.FileServ.Rsync.Account"
	fsWS          = "SYNO.Core.FileServ.ServiceDiscovery.WSTransfer"
	fsTimeMachine = "SYNO.Core.FileServ.ServiceDiscovery"
	fsTransferLog = "SYNO.Core.SyslogClient.FileTransfer"
	fsTFTP        = "SYNO.Core.TFTP"
	fsReflink     = "SYNO.Core.FileServ.ReflinkCopy"
	fsMSDFS       = "SYNO.Core.FileServ.SMB.MSDFS"
	fsLevels      = "levels"
)

// nfsShared are the NFS keys NFS get and NFS.AdvancedSetting get both show.
var nfsShared = []string{"nfs_v4_domain", "read_size", "write_size", "unix_pri_enable"}

type fileServiceState struct {
	groups   map[string]map[string]any
	chroot   []map[string]any
	accounts []map[string]any
	// ftpOffered are the shared folders DSM offers for anonymous FTP.
	ftpOffered map[string]bool
	// accountHold is how long an rsync account write waits before it is
	// served (HoldRsyncAccountWrites); accountWrites counts the writes
	// waiting or being served.
	accountHold   time.Duration
	accountWrites int
}

func fileServiceDefaults() map[string]map[string]any {
	return map[string]map[string]any{
		fsSMB: {
			"disable_shadow_copy": false, "disable_strict_allocate": false, "enable_access_based_share_enum": false,
			"enable_adserver": nil, "enable_aio_read": false, "enable_delete_vetofiles": false, "enable_dirsort": false,
			"enable_durable_handles": false, "enable_enhance_log": false, "enable_fruit_locking": false, "enable_kerberos": false,
			"enable_local_master_browser": false, "enable_mask": false, "enable_msdfs": false, "enable_multichannel": false,
			"enable_ntlmv1_auth": false, "enable_op_lock": true, "enable_perf_chart": false, "enable_reset_on_zero_vc": false,
			"enable_samba": true, "enable_server_signing": 0, "enable_smb2_leases": true, "enable_smb3_directory_leasing": true,
			"enable_strict_sync": false, "enable_symlink": true, "enable_syno_catia": true, "enable_synotify": true,
			"enable_vetofile": false, "enable_widelink": false, "offline_files_support": false,
			"smb3_directory_leasing_scope": "home_only", "smb_encrypt_transport": 1, "smb_max_protocol": 3, "smb_min_protocol": 1,
			"syno_wildcard_search": false, "vetofile": "", "wins": "", "workgroup": "WORKGROUP",
		},
		fsNFS: {
			"enable_nfs": false, "enable_nfs_v4": false, "enabled_minor_ver": 0, "nfs_v4_domain": "", "read_size": 8192,
			"support_encrypt_share": 1, "support_major_ver": 4, "support_minor_ver": 1, "unix_pri_enable": true, "write_size": 8192,
		},
		fsNFSAdvanced: {"custom_port_enable": 0, "nlm_port": 0, "statd_port": 0},
		fsAFP:         {"enable_afp": false, "enable_disconnect_quick": false, "enable_umask": false, "time_machine": ""},
		fsFTP: {
			"custom_port": "55536:55899", "custom_port_range": false, "enable_ascii": false, "enable_fips": false,
			"enable_flow_ctrl": false, "enable_ftp": false, "enable_ftps": false, "enable_fxp": false, "ext_ip": "",
			"max_conn_per_ip": 0, "maxdownloadrate": 0, "maxuploadrate": 0, "modify_time_std": "utc", "portnum": 21,
			"timeout": 300, "use_ext_ip": false, "utf8_mode": 1,
		},
		fsSFTP:        {"enable": false, "portnum": 22},
		fsFTPSecurity: {"anonymous": false, "anonymous_chroot": false, "anonymous_chroot_share": "", "enable_umask": false, "user_chroot": false},
		fsRsync:       {"enable": false, "enable_custom_config": false, "enable_rsync_account": false, "rsync_sshd_port": "22"},
		fsWS:          {"enable_wstransfer": true},
		fsTimeMachine: {"enable_afp_time_machine": false, "enable_smb_time_machine": false, "time_machine_disable_shares": []any{}, "time_machine_shares": []any{}},
		fsTransferLog: {"afp": false, "cifs": true, "filestation": false, "ftp": false, "tftp": false, "webdav": false},
		fsLevels:      {"create": "0", "delete": "1", "move": "0", "permission change": "0", "read": "0", "rename": "1", "write": "0"},
		fsTFTP:        {"enable": false, "enable_log": false, "endip": "255.255.255.255", "permission": "r", "root_path": "", "startip": "0.0.0.0", "timeout": 3},
		fsReflink:     {"reflink_copy_enable": false},
		fsMSDFS:       {"max_rules": 1024, "rules": []any{}},
	}
}

func init() {
	apis := map[string]API{}
	for name, versions := range map[string][2]int{
		fsSMB: {1, 3}, fsNFS: {1, 3}, fsNFSAdvanced: {1, 1}, fsAFP: {1, 2}, fsFTP: {1, 3}, fsSFTP: {1, 1},
		fsFTPSecurity: {1, 1}, fsFTPChroot: {2, 2}, fsRsync: {1, 1}, fsRsyncAcct: {1, 1}, fsWS: {1, 1},
		fsTimeMachine: {1, 1}, fsTransferLog: {1, 1}, fsTFTP: {1, 1}, fsReflink: {1, 1}, fsMSDFS: {1, 1},
	} {
		apis[name] = API{Path: "entry.cgi", MinVersion: versions[0], MaxVersion: versions[1], RequestFormat: "JSON"}
	}

	register(apis, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if _, ok := apis[api]; !ok {
			return false
		}

		if api == fsRsyncAcct && method != "list" {
			defer f.holdAccountWrite(method)()
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		data, code := f.fileService(api, method, form)
		if code != 0 {
			replyFail(w, code)
		} else {
			replyOK(w, data)
		}

		return true
	})
}

// fileServices returns the file-service state. Callers hold f.mu.
func (f *Fake) fileServices() *fileServiceState {
	return familyState(f, "fileservice", func() *fileServiceState {
		return &fileServiceState{groups: fileServiceDefaults()}
	})
}

// fileServiceParams decodes a request's parameters, without the envelope.
func fileServiceParams(form url.Values) (map[string]any, bool) {
	out := map[string]any{}

	for key := range form {
		switch key {
		case "api", "version", "method", "_sid":
			continue
		}

		var v any
		if err := json.Unmarshal([]byte(form.Get(key)), &v); err != nil {
			return nil, false
		}

		out[key] = v
	}

	return out, true
}

func (f *Fake) fileService(api, method string, form url.Values) (any, int) {
	s := f.fileServices()

	p, ok := fileServiceParams(form)
	if !ok {
		return nil, 120
	}

	switch api {
	case fsRsyncAcct:
		return f.rsyncAccount(s, method, p)
	case fsFTPChroot:
		return f.ftpChroot(s, method, p)
	case fsTransferLog:
		switch method {
		case "get_level", "set_level":
			if p["protocol"] != "cifs" {
				return nil, codeLogProtocol
			}

			if method == "get_level" {
				return maps.Clone(s.groups[fsLevels]), 0
			}

			// DSM keeps the levels it is sent, and drops the others.
			level, _ := p["loglevel"].(map[string]any)
			s.groups[fsLevels] = maps.Clone(level)

			return nil, 0
		}
	case fsFTPSecurity:
		if method == "list_ftp_share" {
			return map[string]any{"share": f.ftpShares()}, 0
		}
	}

	group := s.groups[api]

	switch method {
	case "get":
		f.readHooks(api + ".get")

		out := maps.Clone(group)

		switch api {
		case fsNFSAdvanced:
			for _, k := range nfsShared {
				out[k] = s.groups[fsNFS][k]
			}
		case fsAFP:
			if form.Get("version") != "1" {
				delete(out, "time_machine")
			}
		case fsTimeMachine:
			// DSM drops shared folders that were deleted.
			kept := []any{}

			for _, name := range group["time_machine_shares"].([]any) {
				if f.hasShare(name.(string)) {
					kept = append(kept, name)
				}
			}

			group["time_machine_shares"], out["time_machine_shares"] = kept, kept
		case fsTFTP:
			// DSM clears a root folder whose shared folder is gone.
			if root, _ := group["root_path"].(string); root != "" && !f.hasShare(strings.Split(root, "/")[0]) {
				group["root_path"], out["root_path"] = "", ""
			}
		}

		return out, 0
	case "set":
		if code := f.refuseFileService(api, group, p); code != 0 {
			return nil, code
		}

		f.storeFileService(s, api, p)

		return nil, 0
	}

	return nil, 103
}

// fileServiceRequired are the keys a set of each API must carry, and the code DSM
// answers without them.
var fileServiceRequired = map[string]struct {
	keys []string
	code int
}{
	fsSMB:  {[]string{"enable_samba"}, codeSMBBadRequest},
	fsNFS:  {[]string{"enable_nfs"}, codeNFSBadRequest},
	fsAFP:  {[]string{"enable_afp"}, codeAFPBadRequest},
	fsFTP:  {[]string{"enable_ftp", "enable_ftps"}, codeFTPBadRequest},
	fsSFTP: {[]string{"enable"}, codeFTPBadRequest},
	// NFS advanced writes carry the whole dialog.
	fsNFSAdvanced: {[]string{"custom_port_enable", "nfs_v4_domain", "nlm_port", "read_size", "statd_port", "unix_pri_enable", "write_size"}, codeNFSBadRequest},
}

// refuseFileService returns the code DSM answers a set with, or 0. Callers
// hold f.mu.
func (f *Fake) refuseFileService(api string, group, p map[string]any) int {
	if r, ok := fileServiceRequired[api]; ok {
		for _, k := range r.keys {
			if _, ok := p[k]; !ok {
				return r.code
			}
		}
	}

	switch api {
	case fsTimeMachine:
		names, _ := p["time_machine_shares"].([]any)
		if slices.ContainsFunc(names, func(v any) bool { name, _ := v.(string); return !f.hasShare(name) }) {
			return codeShareNotFound
		}
	case fsSMB:
		// DSM refuses the lowest protocol without the highest.
		if p["smb_min_protocol"] != nil && p["smb_max_protocol"] == nil {
			return codeSMBProtocols
		}

		if name, ok := p["workgroup"].(string); ok && (name == "" || len(name) > 15 || name[0] == ' ' || strings.ContainsAny(name, `*"`)) {
			return codeSMBBadRequest
		}

		if ip, ok := p["wins"].(string); ok && ip != "" && net.ParseIP(ip) == nil {
			return codeSMBBadRequest
		}
	case fsNFSAdvanced:
		// DSM answers the flag as a number and refuses it back as one.
		if _, ok := p["custom_port_enable"].(bool); !ok {
			return codeNFSBadRequest
		}
	case fsTFTP:
		if v, ok := p["root_path"]; ok {
			root, _ := v.(string)
			if root == "" || strings.HasPrefix(root, "/") {
				return codeTFTPRootPath
			}

			if _, ok := f.node("/" + root); !ok {
				return codeTFTPRootPath
			}
		}

		for _, key := range []string{"startip", "endip"} {
			if ip, ok := p[key].(string); ok && net.ParseIP(ip).To4() == nil {
				return codeTFTPClientRange
			}
		}

		on, sent := p["enable"].(bool)
		if !sent {
			on, _ = group["enable"].(bool)
		}

		// DSM refuses, but stores the flag all the same.
		if on && group["root_path"] == "" && p["root_path"] == nil {
			group["enable"] = true
			return codeTFTPNoRoot
		}
	case fsFTP:
		if ext, ok := p["ext_ip"]; ok && ext == "" {
			return codeFTPBadRequest
		}

		if n, ok := p["timeout"].(float64); ok && (n < 1 || n > 7200) {
			return codeFTPBadTimeout
		}
	case fsFTPSecurity:
		if share, _ := p["anonymous_chroot_share"].(string); share != "" && !slices.Contains(f.ftpShares(), share) {
			return codeFTPAnonymousShare
		}
	case fsSFTP:
		// The provider never moves a listener of DSM's SSH server.
		if port, ok := p["portnum"]; ok && fmt.Sprint(port) != fmt.Sprint(group["portnum"]) {
			f.neverSent("SYNO.Core.FileServ.FTP.SFTP.set moves the port from %v to %v", group["portnum"], port)
		}
	}

	return 0
}

// storeFileService stores a set's keys, with the changes DSM makes by itself.
// Callers hold f.mu.
func (f *Fake) storeFileService(s *fileServiceState, api string, p map[string]any) {
	group := s.groups[api]

	switch api {
	case fsSMB:
		// Turning op locks off turns the leases off; turning directory
		// leasing on without its scope sets the scope to all.
		if on, ok := p["enable_op_lock"].(bool); ok && !on {
			p["enable_smb2_leases"], p["enable_smb3_directory_leasing"] = false, false
		}

		if on, ok := p["enable_smb3_directory_leasing"].(bool); ok && on && p["smb3_directory_leasing_scope"] == nil {
			p["smb3_directory_leasing_scope"] = "all"
		}

		// DSM never empties the veto file list.
		if p["vetofile"] == "" {
			delete(p, "vetofile")
		}
	case fsRsync:
		// A set without enable turns rsync off.
		if _, ok := p["enable"]; !ok {
			p["enable"] = false
		}
	case fsNFSAdvanced:
		// DSM keeps the shared keys in NFS, and the flag as a number.
		for _, k := range nfsShared {
			if v, ok := p[k]; ok {
				s.groups[fsNFS][k] = v
				delete(p, k)
			}
		}

		delete(p, "enable_nfs")

		if on, ok := p["custom_port_enable"].(bool); ok {
			p["custom_port_enable"] = map[bool]int{false: 0, true: 1}[on]
		}
	}

	maps.Copy(group, p)
}

// ftpShares are the shared folders anonymous FTP users may be confined to:
// on DSM not every shared folder (a new one is not), so the fake offers the
// existing ones a test named with OfferFTPShare. Callers hold f.mu.
func (f *Fake) ftpShares() []string {
	out := []string{}

	for name := range f.fileServices().ftpOffered {
		if f.hasShare(name) {
			out = append(out, name)
		}
	}

	slices.Sort(out)

	return out
}

func (f *Fake) ftpChroot(s *fileServiceState, method string, p map[string]any) (any, int) {
	switch method {
	case "load":
		f.readHooks(fsFTPChroot + ".load")

		rules := make([]map[string]any, 0, len(s.chroot))

		for _, r := range s.chroot {
			rule := maps.Clone(r)
			path, _ := r["path"].(string)
			_, exists := f.node(path)
			rule["path_exist"] = exists || path == "/home"
			rules = append(rules, rule)
		}

		return map[string]any{"rules": rules, "total": len(rules)}, 0
	case "save":
		list, ok := p["rules"].([]any)
		if !ok {
			return nil, 120
		}

		s.chroot = nil

		for _, item := range list {
			r, _ := item.(map[string]any)
			s.chroot = append(s.chroot, map[string]any{"type": r["type"], "name": r["name"], "path": r["path"]})
		}

		return nil, 0
	}

	return nil, 103
}

// HoldRsyncAccountWrites makes every rsync account create, set and delete
// wait for d before it is served, and fails the test when another one
// arrives meanwhile: the provider must send them one at a time.
func (f *Fake) HoldRsyncAccountWrites(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fileServices().accountHold = d
}

// holdAccountWrite waits as HoldRsyncAccountWrites set, reporting a write
// that overlaps another, and returns the function that ends the write. The
// reply is sent after that function runs. Callers do not hold f.mu.
func (f *Fake) holdAccountWrite(method string) func() {
	f.mu.Lock()
	s := f.fileServices()

	if s.accountHold == 0 {
		f.mu.Unlock()
		return func() {}
	}

	s.accountWrites++
	if s.accountWrites > 1 {
		f.t.Errorf("dsmfake: %s.%s arrived while another rsync account write was in flight", fsRsyncAcct, method)
	}

	hold := s.accountHold
	f.mu.Unlock()

	time.Sleep(hold)

	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()

		s.accountWrites--
	}
}

func (f *Fake) rsyncAccount(s *fileServiceState, method string, p map[string]any) (any, int) {
	name, _ := p["name"].(string)

	if method == "list" {
		f.readHooks(fsRsyncAcct + ".list")
	}

	// Deleting a user deletes its account.
	s.accounts = slices.DeleteFunc(s.accounts, func(a map[string]any) bool { return !f.hasUser(a["name"].(string)) })

	find := func(name string) int {
		return slices.IndexFunc(s.accounts, func(a map[string]any) bool { return a["name"] == name })
	}

	switch method {
	case "list":
		return map[string]any{"account_list": orEmpty(slices.Clone(s.accounts))}, 0
	case "create":
		switch {
		case !f.hasUser(name):
			return nil, codeRsyncNoUser
		case find(name) >= 0:
			return nil, codeRsyncExists
		}

		s.accounts = append(s.accounts, map[string]any{"name": name, "description": ""})
		slices.SortFunc(s.accounts, func(a, b map[string]any) int { return strings.Compare(a["name"].(string), b["name"].(string)) })

		return nil, 0
	case "set":
		if find(name) < 0 {
			return nil, codeRsyncNoUser
		}

		return nil, 0
	case "delete":
		names, _ := p["name_list"].([]any)
		for _, n := range names {
			i := find(n.(string))
			if i < 0 {
				return nil, codeRsyncNoUser
			}

			s.accounts = slices.Delete(s.accounts, i, i+1)
		}

		return nil, 0
	}

	return nil, 103
}

// hasShare reports whether DSM has a shared folder named name. Callers hold
// f.mu.
func (f *Fake) hasShare(name string) bool {
	return slices.ContainsFunc(f.Shares, func(sh map[string]any) bool { return sh["name"] == name })
}

// hasUser reports whether DSM has a local user named name. Callers hold f.mu.
func (f *Fake) hasUser(name string) bool {
	return slices.ContainsFunc(f.Users, func(u map[string]any) bool { return u["name"] == name })
}

// FileServiceSetting returns DSM's value of key in a file-service API's
// setting group, such as ("SYNO.Core.FileServ.SMB", "enable_dirsort"). The
// transfer log's SMB levels are under the API "levels".
func (f *Fake) FileServiceSetting(api, key string) any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.fileServices().groups[api][key]
}

// SetFileServiceSetting changes a file-service setting, as someone working in
// DSM would.
func (f *Fake) SetFileServiceSetting(api, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.fileServices().groups[api][key] = v
}

// FTPChrootRules returns the FTP chroot rules as "type:name:path".
func (f *Fake) FTPChrootRules() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []string
	for _, r := range f.fileServices().chroot {
		out = append(out, r["type"].(string)+":"+r["name"].(string)+":"+r["path"].(string))
	}

	return out
}

// AddFTPChrootRule adds a rule, as someone working in DSM would.
func (f *Fake) AddFTPChrootRule(typ, name, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.fileServices()
	s.chroot = append(s.chroot, map[string]any{"type": typ, "name": name, "path": path})
}

// AddFTPChrootRuleOnRead adds a rule right before the nth chroot rules load
// from now answers: plan reads once, and apply reads again, so 2 lands
// between them.
func (f *Fake) AddFTPChrootRuleOnRead(nth int, typ, name, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead(fsFTPChroot+".load", nth, func() {
		s := f.fileServices()
		s.chroot = append(s.chroot, map[string]any{"type": typ, "name": name, "path": path})
	})
}

// SetFileServiceSettingOnRead changes a file-service setting right before
// the nth get of its API from now answers, as SetFileServiceSetting does.
func (f *Fake) SetFileServiceSettingOnRead(nth int, api, key string, v any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead(api+".get", nth, func() { f.fileServices().groups[api][key] = v })
}

// RsyncAccounts returns the names of the rsync accounts.
func (f *Fake) RsyncAccounts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []string
	for _, a := range f.fileServices().accounts {
		out = append(out, a["name"].(string))
	}

	return out
}

// AddRsyncAccount gives a user an rsync account, as someone working in DSM
// would.
func (f *Fake) AddRsyncAccount(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.addRsyncAccount(name)
}

// AddRsyncAccountOnRead gives a user an rsync account right before the nth
// list of the accounts from now answers: plan reads once, and apply reads
// again, so 2 lands between them.
func (f *Fake) AddRsyncAccountOnRead(nth int, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.onRead(fsRsyncAcct+".list", nth, func() { f.addRsyncAccount(name) })
}

// addRsyncAccount is AddRsyncAccount. Callers hold f.mu.
func (f *Fake) addRsyncAccount(name string) {
	s := f.fileServices()
	s.accounts = append(s.accounts, map[string]any{"name": name, "description": ""})
}

// OfferFTPShare makes DSM offer a shared folder for anonymous FTP, as it
// offers some.
func (f *Fake) OfferFTPShare(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.fileServices()
	if s.ftpOffered == nil {
		s.ftpOffered = map[string]bool{}
	}

	s.ftpOffered[name] = true
}

// RemoveRsyncAccount deletes a user's rsync account, as someone working in DSM
// would.
func (f *Fake) RemoveRsyncAccount(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.fileServices()
	s.accounts = slices.DeleteFunc(s.accounts, func(a map[string]any) bool { return a["name"] == name })
}
