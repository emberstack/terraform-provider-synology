package fileservice

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var nfsSizes = map[int64]bool{4096: true, 8192: true, 16384: true, 32768: true}

// portField is a port setting: an integer that is not one of DSM's web
// ports.
func portField(name, key, desc string) field {
	f := intField(name, 0, key, desc, 1, 65535)
	f.check = portCheck

	return f
}

func sizeCheck(v attr.Value) string {
	if n := v.(types.Int64).ValueInt64(); !nfsSizes[n] {
		return fmt.Sprintf("The size is 4096, 8192, 16384 or 32768 bytes; got %d.", n)
	}

	return ""
}

var nfsAdvancedSpec = &spec{
	typeName: "fileservice_nfs_advanced",
	group:    "nfs_advanced",
	kind:     "NFS advanced settings",
	description: "The NFS advanced settings (Control Panel > File Services > NFS > Advanced Settings). DSM restarts NFS when the " +
		"custom ports change while NFS runs. The NFS Kerberos keytab and ID mapping are not managed.",
	lock:   nfsLock,
	budget: readBackBudget,
	// DSM refuses a set without the whole dialog (2301), so every write
	// carries all of it. It does not need NFS's enable_nfs, which DSM's own
	// page adds.
	parts: []part{
		{group: dsmfileservice.NFSAdvanced, always: []string{"custom_port_enable", "statd_port", "nlm_port", "read_size", "write_size", "nfs_v4_domain", "unix_pri_enable"}},
	},
	fields: []field{
		boolField("apply_default_umask", 0, "unix_pri_enable", "Whether DSM's default UNIX permission mask applies to new files."),
		boolField("custom_ports_enabled", 0, "custom_port_enable", "Whether statd and nlockmgr listen on `statd_port` and `nlm_port` instead of dynamic ports."),
		portField("statd_port", "statd_port", "The statd port, 1 to 65535 and not DSM's web ports 5000 and 5001, with `custom_ports_enabled`; 0 while DSM has none."),
		portField("nlm_port", "nlm_port", "The nlockmgr port, 1 to 65535, not DSM's web ports 5000 and 5001 and not `statd_port`, with "+
			"`custom_ports_enabled`; 0 while DSM has none."),
		func() field {
			f := intField("read_size", 0, "read_size", "The NFS read packet size for UDP clients, in bytes: 4096, 8192, 16384 or 32768.", 0, 0)
			f.check = sizeCheck

			return f
		}(),
		func() field {
			f := intField("write_size", 0, "write_size", "The NFS write packet size for UDP clients, in bytes: 4096, 8192, 16384 or 32768.", 0, 0)
			f.check = sizeCheck

			return f
		}(),
		stringField("nfs4_domain", 0, "nfs_v4_domain", "The NFSv4 domain, at most 512 characters; empty for DSM's default. DSM uses it while NFSv4 is on.", func(s string) string {
			if len(s) > 512 {
				return "The NFSv4 domain is at most 512 characters."
			}

			return ""
		}),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		statd, okS := cfg.knownInt("statd_port")
		nlm, okN := cfg.knownInt("nlm_port")
		custom, okC := cfg.knownBool("custom_ports_enabled")
		ports := cfg.set("statd_port") || cfg.set("nlm_port")

		if okS && okN && statd == nlm {
			diags.AddAttributeError(path.Root("nlm_port"), "Conflicting NFS settings", "statd_port and nlm_port must differ.")
		}

		if okC && custom && (!cfg.set("statd_port") || !cfg.set("nlm_port")) {
			diags.AddAttributeError(path.Root("custom_ports_enabled"), "Conflicting NFS settings", "custom_ports_enabled = true needs statd_port and nlm_port.")
		}

		if ports && (!cfg.set("custom_ports_enabled") || (okC && !custom)) {
			diags.AddAttributeError(path.Root("custom_ports_enabled"), "Conflicting NFS settings", "statd_port and nlm_port need custom_ports_enabled = true.")
		}
	},
	companion: func(_ int, w map[string]any, _ values, cur reading) {
		// DSM answers the flag as 0 or 1, but refuses it back as a number
		// (2301): it takes a boolean, as its page sends it.
		if _, set := w["custom_port_enable"]; !set {
			if b := cur.raw[0].Bool("custom_port_enable"); b != nil {
				w["custom_port_enable"] = *b
			}
		}
	},
}

// NewFileServiceNFSAdvancedResource returns the synology_fileservice_nfs_advanced resource.
func NewFileServiceNFSAdvancedResource() resource.Resource { return newSettings(nfsAdvancedSpec)() }
