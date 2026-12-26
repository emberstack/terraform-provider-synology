package fileservice

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

// packetSize admits what DSM keeps whole: it cuts a longer number to its first
// five digits.
var packetSize = rangeCheck(0, 99999)

// customPortCheck admits a port, or 0, which DSM shows while it has none and
// takes back.
func customPortCheck(n int64) string {
	if n == 0 {
		return ""
	}

	return portCheck(n)
}

// maxNFSDomain is the longest NFSv4 domain DSM was seen to keep, in bytes. It
// acknowledges one of 512 and keeps the domain it had.
const maxNFSDomain = 511

var nfsAdvancedSpec = &spec{
	typeName: "fileservice_nfs_advanced",
	id:       "nfs_advanced",
	kind:     "NFS advanced settings",
	description: "The NFS advanced settings (Control Panel > File Services > NFS > Advanced Settings). DSM restarts NFS when the " +
		"custom ports change while NFS runs. The NFS Kerberos keytab and ID mapping are not managed.",
	lock:   nfsLock,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.NFSAdvanced},
	fields: []field{
		boolField("apply_default_umask", "unix_pri_enable", "Whether DSM's default UNIX permission mask applies to new files."),
		boolField("custom_ports_enabled", "custom_port_enable", "Whether statd and nlockmgr listen on `statd_port` and `nlm_port` instead of dynamic ports."),
		intField("statd_port", "statd_port", "The statd port, 1 to 65535, used while `custom_ports_enabled` is on; 0 for none.", customPortCheck),
		intField("nlm_port", "nlm_port", "The nlockmgr port, 1 to 65535 and not `statd_port`, used while `custom_ports_enabled` is on; "+
			"0 for none.", customPortCheck),
		intField("read_size", "read_size", "The NFS read packet size for UDP clients, in bytes. DSM's UI offers 4096, 8192, 16384 and 32768.", packetSize),
		intField("write_size", "write_size", "The NFS write packet size for UDP clients, in bytes. DSM's UI offers 4096, 8192, 16384 and 32768.", packetSize),
		stringField("nfs4_domain", "nfs_v4_domain", "The NFSv4 domain, at most 511 bytes; empty for DSM's default. DSM uses it while NFSv4 is on.", func(s string) string {
			if len(s) > maxNFSDomain {
				return fmt.Sprintf("The NFSv4 domain is at most %d bytes.", maxNFSDomain)
			}

			return ""
		}),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		statd, okS := cfg.knownInt("statd_port")
		nlm, okN := cfg.knownInt("nlm_port")

		if okS && okN && statd == nlm && statd != 0 {
			diags.AddAttributeError(path.Root("nlm_port"), "Conflicting NFS settings", "statd_port and nlm_port must differ.")
		}
	},
}

// NewFileServiceNFSAdvancedResource returns the synology_fileservice_nfs_advanced resource.
func NewFileServiceNFSAdvancedResource() resource.Resource {
	return &settingsResource{s: nfsAdvancedSpec}
}
