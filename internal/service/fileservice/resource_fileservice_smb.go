package fileservice

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var (
	smbProtocols   = []option{{"smb1", 0}, {"smb2", 1}, {"smb2_large_mtu", 2}, {"smb3", 3}}
	leasingScopes  = []option{{"home_only", "home_only"}, {"all", "all"}}
	vetoPattern    = regexp.MustCompile(`^(/[^/]+)+/$`)
	printableASCII = regexp.MustCompile(`^[\x20-\x7e]+$`)
)

var smbSpec = &spec{
	typeName: "fileservice_smb",
	id:       "smb",
	kind:     "SMB service",
	description: "The SMB service and its advanced settings (Control Panel > File Services > SMB). DSM restarts SMB when most " +
		"advanced settings change, which drops open SMB sessions. DSM changes some settings itself: turning `opportunistic_locking` " +
		"off turns `smb2_leases` and `smb3_directory_leasing` off; a plan that changes a setting therefore shows the unset ones as " +
		"known after apply. Turning directory leasing on resets its scope to `all` unless the scope is sent too, so the provider " +
		"sends DSM's current scope while `smb3_directory_leasing_scope` is unset. Time Machine, transfer logging and WS-Discovery " +
		"have resources of their own.",
	lock:   dsmfileservice.APISMB,
	budget: serviceBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.SMB},
	fields: []field{
		boolField("enabled", "enable_samba", "Whether the SMB service runs."),
		stringField("workgroup", "workgroup", "The workgroup, 1 to 15 ASCII characters, without `*` or `\"`.", func(s string) string {
			// DSM refuses any other (2001).
			if len(s) < 1 || len(s) > 15 || !printableASCII.MatchString(s) || s[0] == ' ' || strings.ContainsAny(s, `*"`) {
				return fmt.Sprintf("A workgroup is 1 to 15 printable ASCII characters, without * or \", that do not start with a space; got %q.", s)
			}

			return ""
		}),
		stringField("wins_server", "wins", "The WINS server's IPv4 address, or empty for none.", func(s string) string {
			if s == "" {
				return ""
			}

			// DSM refuses a host name (2001).
			return ipv4Check(s)
		}),
		enumField("min_protocol", "smb_min_protocol", "The lowest SMB protocol DSM accepts.", smbProtocols...),
		enumField("max_protocol", "smb_max_protocol", "The highest SMB protocol DSM offers; not below `min_protocol`.", smbProtocols...),
		enumField("transport_encryption", "smb_encrypt_transport", "SMB3 transport encryption: off, as the client asks, or required. Needs `max_protocol = \"smb3\"`.",
			option{"disabled", 0}, option{"client_decides", 1}, option{"required", 2}),
		enumField("server_signing", "enable_server_signing", "Server signing: off for SMB1 only, as the client asks, or required.",
			option{"disabled_for_smb1", 0}, option{"client_decides", 1}, option{"required", 2}),
		boolField("opportunistic_locking", "enable_op_lock", "Whether opportunistic locking is on. Turning it off turns SMB2 leases and SMB3 directory leasing off."),
		boolField("smb2_leases", "enable_smb2_leases", "Whether SMB2 leases are on; needs opportunistic locking."),
		boolField("smb3_directory_leasing", "enable_smb3_directory_leasing", "Whether SMB3 directory leasing is on; needs opportunistic locking."),
		enumField("smb3_directory_leasing_scope", "smb3_directory_leasing_scope", "Which folders directory leasing covers: home folders only, or every shared folder.",
			leasingScopes...),
		boolField("durable_handles", "enable_durable_handles", "Whether durable handles are on, so that clients can reconnect to open files."),
		boolField("mac_character_mapping", "enable_syno_catia", "Whether characters macOS allows and Windows does not are mapped (catia); works best with `symlinks` on."),
		boolField("mac_fruit_locking", "enable_fruit_locking", "Whether macOS (fruit) file locking is on."),
		boolField("local_master_browser", "enable_local_master_browser", "Whether DSM acts as the local master browser."),
		boolField("directory_sort", "enable_dirsort", "Whether directory listings are sorted on the server."),
		boolField("veto_files_enabled", "enable_vetofile", "Whether the files `veto_files` matches are hidden and inaccessible."),
		stringField("veto_files", "vetofile", "The veto file patterns, each between slashes, such as `/*.tmp/Thumbs.db/`. DSM keeps the "+
			"list while `veto_files_enabled` is false, and never empties it: set `veto_files_enabled = false` instead.", func(s string) string {
			if s == "" {
				return "DSM ignores an empty veto file list; set veto_files_enabled = false instead."
			}

			if !vetoPattern.MatchString(s) {
				return fmt.Sprintf("Veto files are patterns between slashes, such as /*.tmp/Thumbs.db/; got %q.", s)
			}

			return ""
		}),
		boolField("delete_veto_files", "enable_delete_vetofiles", "Whether a folder that holds only veto files may be deleted; needs `veto_files_enabled`."),
		boolField("symlinks", "enable_symlink", "Whether clients may follow symbolic links."),
		boolField("wide_links", "enable_widelink", "Whether symbolic links may point outside their shared folder; needs `symlinks`."),
		boolField("reset_on_zero_vc", "enable_reset_on_zero_vc", "Whether a client's other sessions are closed when it opens a session with virtual circuit zero."),
		boolField("debug_log", "enable_enhance_log", "Whether SMB debug logging is on."),
		boolField("apply_default_umask", "enable_mask", "Whether DSM's default UNIX permission mask applies to new files."),
		boolField("strict_allocate_disabled", "disable_strict_allocate", "Whether strict allocation is off, which speeds up writes on some volumes."),
		boolField("ntlmv1_auth", "enable_ntlmv1_auth", "Whether NTLMv1 authentication is accepted."),
		boolField("async_read", "enable_aio_read", "Whether asynchronous reads are on."),
		boolField("change_notify", "enable_synotify", "Whether clients are notified of file changes."),
		boolField("strict_sync", "enable_strict_sync", "Whether every client sync request is written to disk at once."),
		boolField("multichannel", "enable_multichannel", "Whether SMB3 multichannel is on."),
		boolField("wildcard_search", "syno_wildcard_search", "Whether wildcard searches use DSM's search acceleration."),
		boolField("performance_chart", "enable_perf_chart", "Whether DSM records SMB performance for its charts."),
		boolField("previous_versions_disabled", "disable_shadow_copy", "Whether Windows Previous Versions (snapshots) is hidden from clients."),
		boolField("access_based_share_enumeration", "enable_access_based_share_enum", "Whether clients see only the shared folders they may open."),
		boolField("dfs_enabled", "enable_msdfs", "Whether DFS (Microsoft Distributed File System) is on."),
		roBool("ad_server", "enable_adserver", "Whether DSM is a domain controller (Synology Directory Server); null when DSM does not say."),
		roBool("kerberos_enabled", "enable_kerberos", "Whether Kerberos authentication with a keytab is on."),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		needs := func(name, other string) {
			if on, ok := cfg.knownBool(name); ok && on {
				if v, ok := cfg.knownBool(other); ok && !v {
					diags.AddAttributeError(path.Root(name), "Conflicting SMB settings", fmt.Sprintf("%s = true needs %s = true.", name, other))
				}
			}
		}

		// DSM acknowledges each of these without the setting it needs, and
		// leaves it off.
		needs("smb2_leases", "opportunistic_locking")
		needs("smb3_directory_leasing", "opportunistic_locking")
		needs("delete_veto_files", "veto_files_enabled")
		needs("wide_links", "symlinks")

		lo, okLo := cfg.knownString("min_protocol")
		hi, okHi := cfg.knownString("max_protocol")

		rank := func(name string) int {
			return slices.IndexFunc(smbProtocols, func(o option) bool { return o.name == name })
		}

		if okLo && okHi && rank(lo) > rank(hi) {
			diags.AddAttributeError(path.Root("max_protocol"), "Conflicting SMB settings", fmt.Sprintf("max_protocol %q is below min_protocol %q.", hi, lo))
		}

		// DSM acknowledges transport encryption with a lower protocol, and
		// keeps the encryption it had.
		if enc, ok := cfg.knownString("transport_encryption"); ok && enc != "disabled" && okHi && hi != "smb3" {
			diags.AddAttributeError(path.Root("transport_encryption"), "Conflicting SMB settings", "Transport encryption needs max_protocol = \"smb3\".")
		}
	},
	companion: func(_ int, w map[string]any, want values, cur reading) {
		// DSM refuses the lowest protocol without the highest (2002).
		if _, ok := w["smb_min_protocol"]; ok && w["smb_max_protocol"] == nil {
			if raw, ok := cur.raw[0]["smb_max_protocol"]; ok {
				w["smb_max_protocol"] = raw
			}
		}

		// Turning directory leasing on resets the scope unless it is sent
		// too: the configured one, or DSM's current one.
		if _, ok := w["enable_smb3_directory_leasing"]; ok {
			if v, ok := want["smb3_directory_leasing_scope"].(types.String); ok {
				w["smb3_directory_leasing_scope"] = enumWire(v.ValueString(), leasingScopes)
			} else if raw, ok := cur.raw[0]["smb3_directory_leasing_scope"]; ok {
				w["smb3_directory_leasing_scope"] = raw
			}
		}
	},
}

// NewFileServiceSMBResource returns the synology_fileservice_smb resource.
func NewFileServiceSMBResource() resource.Resource { return &settingsResource{s: smbSpec} }
