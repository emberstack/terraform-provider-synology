package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var wsDiscoverySpec = &spec{
	typeName: "fileservice_ws_discovery",
	group:    "ws_discovery",
	kind:     "WS-Discovery setting",
	description: "WS-Discovery (Control Panel > File Services > SMB > Advanced Settings > Others), which shows DSM in " +
		"Windows' Network view. It is useful only while SMB runs.",
	lock:   dsmfileservice.APIWSDiscovery,
	budget: readBackBudget,
	parts:  []part{{group: dsmfileservice.WSDiscovery}},
	fields: []field{
		boolField("enabled", 0, "enable_wstransfer", "Whether DSM announces itself with WS-Discovery."),
	},
}

// NewFileServiceWSDiscoveryResource returns the synology_fileservice_ws_discovery resource.
func NewFileServiceWSDiscoveryResource() resource.Resource { return newSettings(wsDiscoverySpec)() }
