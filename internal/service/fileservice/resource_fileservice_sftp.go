package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var sftpSpec = &spec{
	typeName: "fileservice_sftp",
	group:    "sftp",
	kind:     "SFTP service",
	description: "The SFTP service (Control Panel > File Services > FTP > SFTP). SFTP runs on DSM's SSH server; SSH terminal " +
		"access is a separate setting (Control Panel > Terminal & SNMP). The port is read only: changing it moves a listener " +
		"of DSM's SSH server, so the provider leaves it to DSM, and sends DSM's current port with every write, as DSM's own " +
		"page does.",
	lock:   dsmfileservice.APISFTP,
	budget: readBackBudget,
	// DSM's page sends the port with every write; the provider sends the
	// one DSM has, read under the lock, so a write never moves it.
	parts: []part{{group: dsmfileservice.SFTP, always: []string{"enable", "portnum"}}},
	fields: []field{
		boolField("enabled", 0, "enable", "Whether SFTP is on."),
		roInt("port", 0, "portnum", "The port SFTP listens on."),
	},
}

// NewFileServiceSFTPResource returns the synology_fileservice_sftp resource.
func NewFileServiceSFTPResource() resource.Resource { return newSettings(sftpSpec)() }
