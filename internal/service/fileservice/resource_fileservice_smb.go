package fileservice

import (
	"fmt"
	"regexp"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var (
	smbProtocols  = []option{{"smb1", 0}, {"smb2", 1}, {"smb2_large_mtu", 2}, {"smb3", 3}}
	leasingScopes = []option{{"home_only", "home_only"}, {"all", "all"}}
	vetoPattern   = regexp.MustCompile(`^(/[^/]+)+/$`)
	asciiOnly     = regexp.MustCompile(`^[\x21-\x7e]+$`)
)

var smbSpec = &spec{
	typeName: "fileservice_smb",
	group:    "smb",
	kind:     "SMB service",
	description: "The SMB service and its advanced settings (Control Panel > File Services > SMB). DSM restarts SMB when most " +
		"advanced settings change, which drops open SMB sessions. DSM changes some settings itself: turning `opportunistic_locking` " +
		"off turns `smb2_leases` and `smb3_directory_leasing` off; a plan that changes a setting therefore shows the unset ones as " +
		"known after apply. Turning directory leasing on resets its scope to `all` unless the scope is sent too, so the provider " +
		"sends DSM's current scope while `smb3_directory_leasing_scope` is unset. Time Machine, transfer logging and WS-Discovery " +
		"have resources of their own.",
	lock:   dsmfileservice.APISMB,
	budget: serviceBudget,
	parts:  []part{{group: dsmfileservice.SMB, always: []string{"enable_samba"}}},
	fields: []field{
		boolField("enabled", 0, "enable_samba", "Whether the SMB service runs."),
		stringField("workgroup", 0, "workgroup", "The workgroup, 1 to 15 ASCII characters. DSM keeps it read-only while it is joined to a domain.", func(s string) string {
			if len(s) < 1 || len(s) > 15 || !asciiOnly.MatchString(s) {
				return fmt.Sprintf("A workgroup is 1 to 15 printable ASCII characters without spaces; got %q.", s)
			}

			return ""
		}),
		stringField("wins_server", 0, "wins", "The WINS server's IPv4 address, or empty for none.", func(s string) string {
			if s == "" {
				return ""
			}

			return ipv4Check(s)
		}),
		enumField("min_protocol", 0, "smb_min_protocol", "The lowest SMB protocol DSM accepts.", smbProtocols[:3]...),
		enumField("max_protocol", 0, "smb_max_protocol", "The highest SMB protocol DSM offers; not below `min_protocol`.", smbProtocols...),
		enumField("transport_encryption", 0, "smb_encrypt_transport", "SMB3 transport encryption: off, as the client asks, or required. Needs `max_protocol = \"smb3\"`; `required` also turns opportunistic locking off.",
			option{"disabled", 0}, option{"client_decides", 1}, option{"required", 2}),
		enumField("server_signing", 0, "enable_server_signing", "Server signing: off for SMB1 only, as the client asks, or required.",
			option{"disabled_for_smb1", 0}, option{"client_decides", 1}, option{"required", 2}),
		boolField("opportunistic_locking", 0, "enable_op_lock", "Whether opportunistic locking is on. Turning it off turns SMB2 leases and SMB3 directory leasing off."),
		boolField("smb2_leases", 0, "enable_smb2_leases", "Whether SMB2 leases are on; needs opportunistic locking."),
		boolField("smb3_directory_leasing", 0, "enable_smb3_directory_leasing", "Whether SMB3 directory leasing is on; needs opportunistic locking."),
		enumField("smb3_directory_leasing_scope", 0, "smb3_directory_leasing_scope", "Which folders directory leasing covers: home folders only, or every shared folder.",
			leasingScopes...),
		boolField("durable_handles", 0, "enable_durable_handles", "Whether durable handles are on, so that clients can reconnect to open files."),
		boolField("mac_character_mapping", 0, "enable_syno_catia", "Whether characters macOS allows and Windows does not are mapped (catia); works best with `symlinks` on."),
		boolField("mac_fruit_locking", 0, "enable_fruit_locking", "Whether macOS (fruit) file locking is on."),
		boolField("local_master_browser", 0, "enable_local_master_browser", "Whether DSM acts as the local master browser."),
		boolField("directory_sort", 0, "enable_dirsort", "Whether directory listings are sorted on the server."),
		boolField("veto_files_enabled", 0, "enable_vetofile", "Whether the files `veto_files` matches are hidden and inaccessible."),
		stringField("veto_files", 0, "vetofile", "The veto file patterns, each between slashes, such as `/*.tmp/Thumbs.db/`. DSM keeps the "+
			"list while `veto_files_enabled` is false, and never empties it: set `veto_files_enabled = false` instead.", func(s string) string {
			if s == "" {
				return "DSM ignores an empty veto file list; set veto_files_enabled = false instead."
			}

			if !vetoPattern.MatchString(s) {
				return fmt.Sprintf("Veto files are patterns between slashes, such as /*.tmp/Thumbs.db/; got %q.", s)
			}

			return ""
		}),
		boolField("delete_veto_files", 0, "enable_delete_vetofiles", "Whether a folder that holds only veto files may be deleted; needs `veto_files_enabled`."),
		boolField("symlinks", 0, "enable_symlink", "Whether clients may follow symbolic links."),
		boolField("wide_links", 0, "enable_widelink", "Whether symbolic links may point outside their shared folder; needs `symlinks`."),
		boolField("reset_on_zero_vc", 0, "enable_reset_on_zero_vc", "Whether a client's other sessions are closed when it opens a session with virtual circuit zero."),
		boolField("debug_log", 0, "enable_enhance_log", "Whether SMB debug logging is on."),
		boolField("apply_default_umask", 0, "enable_mask", "Whether DSM's default UNIX permission mask applies to new files."),
		boolField("strict_allocate_disabled", 0, "disable_strict_allocate", "Whether strict allocation is off, which speeds up writes on some volumes."),
		boolField("ntlmv1_auth", 0, "enable_ntlmv1_auth", "Whether NTLMv1 authentication is accepted. It is insecure; leave it off unless an old client needs it."),
		boolField("async_read", 0, "enable_aio_read", "Whether asynchronous reads are on."),
		boolField("change_notify", 0, "enable_synotify", "Whether clients are notified of file changes."),
		boolField("strict_sync", 0, "enable_strict_sync", "Whether every client sync request is written to disk at once."),
		boolField("multichannel", 0, "enable_multichannel", "Whether SMB3 multichannel is on; needs `async_read`. DSM refuses it while a network bond exists."),
		boolField("wildcard_search", 0, "syno_wildcard_search", "Whether wildcard searches use DSM's search acceleration."),
		boolField("performance_chart", 0, "enable_perf_chart", "Whether DSM records SMB performance for its charts."),
		boolField("previous_versions_disabled", 0, "disable_shadow_copy", "Whether Windows Previous Versions (snapshots) is hidden from clients."),
		boolField("access_based_share_enumeration", 0, "enable_access_based_share_enum", "Whether clients see only the shared folders they may open."),
		boolField("dfs_enabled", 0, "enable_msdfs", "Whether DFS (Microsoft Distributed File System) is on; needs `enabled`."),
		roBool("ad_server", 0, "enable_adserver", "Whether DSM is a domain controller (Synology Directory Server); null when DSM does not say."),
		roBool("kerberos_enabled", 0, "enable_kerberos", "Whether Kerberos authentication with a keytab is on."),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		needs := func(name, other string, otherWant bool) {
			if on, ok := cfg.knownBool(name); ok && on {
				if v, ok := cfg.knownBool(other); ok && v != otherWant {
					diags.AddAttributeError(path.Root(name), "Conflicting SMB settings", fmt.Sprintf("%s = true needs %s = %v.", name, other, otherWant))
				}
			}
		}

		needs("smb2_leases", "opportunistic_locking", true)
		needs("smb3_directory_leasing", "opportunistic_locking", true)
		needs("delete_veto_files", "veto_files_enabled", true)
		needs("wide_links", "symlinks", true)
		needs("multichannel", "async_read", true)
		needs("dfs_enabled", "enabled", true)

		lo, okLo := cfg.knownString("min_protocol")
		hi, okHi := cfg.knownString("max_protocol")

		if okLo && okHi && index(smbProtocols, lo) > index(smbProtocols, hi) {
			diags.AddAttributeError(path.Root("max_protocol"), "Conflicting SMB settings", fmt.Sprintf("max_protocol %q is below min_protocol %q.", hi, lo))
		}

		if enc, ok := cfg.knownString("transport_encryption"); ok && enc != "disabled" {
			if okHi && hi != "smb3" {
				diags.AddAttributeError(path.Root("transport_encryption"), "Conflicting SMB settings", "Transport encryption needs max_protocol = \"smb3\".")
			}

			if on, ok := cfg.knownBool("opportunistic_locking"); ok && on && enc == "required" {
				diags.AddAttributeError(path.Root("transport_encryption"), "Conflicting SMB settings",
					"DSM turns opportunistic locking off while transport encryption is required; set opportunistic_locking = false or leave it unset.")
			}
		}
	},
	companion: func(_ int, w map[string]any, want values, cur reading) {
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

func index(options []option, name string) int {
	for i, o := range options {
		if o.name == name {
			return i
		}
	}

	return -1
}

// NewFileServiceSMBResource returns the synology_fileservice_smb resource.
func NewFileServiceSMBResource() resource.Resource { return newSettings(smbSpec)() }
