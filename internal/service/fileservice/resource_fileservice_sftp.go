package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var sftpSpec = &spec{
	typeName: "fileservice_sftp",
	id:       "sftp",
	kind:     "SFTP service",
	description: "The SFTP service (Control Panel > File Services > FTP > SFTP). SFTP runs on DSM's SSH server; SSH terminal " +
		"access is a separate setting (Control Panel > Terminal & SNMP). The port is read only: changing it moves a listener " +
		"of DSM's SSH server, so the provider leaves it to DSM, and sends DSM's current port with every write, as DSM's own " +
		"page does.",
	lock:   dsmfileservice.APISFTP,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.SFTP},
	fields: []field{
		boolField("enabled", "enable", "Whether SFTP is on."),
		roInt("port", "portnum", "The port SFTP listens on."),
	},
}

// NewFileServiceSFTPResource returns the synology_fileservice_sftp resource.
func NewFileServiceSFTPResource() resource.Resource { return &settingsResource{s: sftpSpec} }
