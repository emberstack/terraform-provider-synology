package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var reflinkSpec = &spec{
	typeName: "fileservice_reflink_copy",
	id:       "reflink_copy",
	kind:     "reflink copy setting",
	description: "Fast copy with reflinks (Control Panel > File Services > Advanced): on a Btrfs volume, file copies made " +
		"through File Station and SMB share their blocks until changed.",
	lock:   dsmfileservice.APIReflinkCopy,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.ReflinkCopy},
	fields: []field{
		boolField("enabled", "reflink_copy_enable", "Whether copies use reflinks."),
	},
}

// NewFileServiceReflinkCopyResource returns the synology_fileservice_reflink_copy resource.
func NewFileServiceReflinkCopyResource() resource.Resource { return &settingsResource{s: reflinkSpec} }
