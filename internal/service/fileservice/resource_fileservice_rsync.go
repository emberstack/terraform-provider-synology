package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var rsyncSpec = &spec{
	typeName: "fileservice_rsync",
	group:    "rsync",
	kind:     "rsync service",
	description: "The rsync service (Control Panel > File Services > rsync), which lets other servers back up to DSM with " +
		"rsync. Rsync accounts are `synology_fileservice_rsync_account`. The SSH port for rsync over SSH is read only, because " +
		"it belongs to DSM's SSH server. DSM's own page also turns the Shared Folder Sync server on and off with rsync; the " +
		"provider does not.",
	lock:   dsmfileservice.APIRsync,
	budget: readBackBudget,
	// DSM reads a set without enable as enable: false.
	parts: []part{{group: dsmfileservice.Rsync, always: []string{"enable", "enable_rsync_account"}}},
	fields: []field{
		boolField("enabled", 0, "enable", "Whether the rsync service runs."),
		boolField("accounts_enabled", 0, "enable_rsync_account", "Whether rsync accounts (passwords for rsync only) are used instead of DSM passwords."),
		roInt("ssh_port", 0, "rsync_sshd_port", "The SSH port rsync over SSH uses."),
		roBool("custom_config_enabled", 0, "enable_custom_config", "Whether DSM uses a custom rsync configuration, which only DSM support sets."),
	},
}

// NewFileServiceRsyncResource returns the synology_fileservice_rsync resource.
func NewFileServiceRsyncResource() resource.Resource { return newSettings(rsyncSpec)() }
