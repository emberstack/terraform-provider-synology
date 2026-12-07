package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var afpSpec = &spec{
	typeName: "fileservice_afp",
	group:    "afp",
	kind:     "AFP service",
	description: "The AFP service (Control Panel > File Services > AFP). AFP is deprecated: while it runs, DSM shows " +
		"administrators a notification suggesting to turn it off. DSM restarts AFP when its advanced settings change.",
	lock:   dsmfileservice.APIAFP,
	budget: serviceBudget,
	parts:  []part{{group: dsmfileservice.AFP, always: []string{"enable_afp"}}},
	fields: []field{
		boolField("enabled", 0, "enable_afp", "Whether the AFP service runs."),
		boolField("quick_disconnect", 0, "enable_disconnect_quick", "Whether AFP connections are closed at once when a client goes away."),
		boolField("apply_default_umask", 0, "enable_umask", "Whether DSM's default UNIX permission mask applies to new files."),
	},
}

// NewFileServiceAFPResource returns the synology_fileservice_afp resource.
func NewFileServiceAFPResource() resource.Resource { return newSettings(afpSpec)() }
