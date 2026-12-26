package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// smbOperations are the SMB operations DSM can log, by attribute and by
// DSM's key.
var smbOperations = []struct{ attr, key, desc string }{
	{"create", "create", "Creating files and folders."},
	{"write", "write", "Writing files."},
	{"move", "move", "Moving files and folders."},
	{"delete", "delete", "Deleting files and folders."},
	{"read", "read", "Reading files."},
	{"rename", "rename", "Renaming files and folders."},
	{"permission_change", "permission change", "Changing permissions."},
}

var smbOperationTypes = func() map[string]attr.Type {
	out := map[string]attr.Type{}
	for _, op := range smbOperations {
		out[op.attr] = types.BoolType
	}

	return out
}()

// levelsPart is TransferLogLevels' index in transferLogSpec.parts.
const levelsPart = 1

func smbOperationsField() field {
	attrs := map[string]schema.Attribute{}
	for _, op := range smbOperations {
		attrs[op.attr] = schema.BoolAttribute{Description: op.desc, Required: true}
	}

	return field{
		name: "smb_operations", partIndex: levelsPart,
		attr: schema.SingleNestedAttribute{
			Description: "Which SMB operations the log records while `smb` is on. Set all seven together. DSM restarts SMB when they change.",
			Attributes:  attrs,
			Optional:    true,
			Computed:    true,
			PlanModifiers: []planmodifier.Object{
				kit.KeepUnset(),
			},
		},
		// DSM answers each level as the string "0" or "1".
		decode: lenient(func(o dsm.Object) attr.Value {
			vals := map[string]attr.Value{}

			for _, op := range smbOperations {
				s := o.String(op.key)
				if s == nil || (*s != "0" && *s != "1") {
					return types.ObjectNull(smbOperationTypes)
				}

				vals[op.attr] = types.BoolValue(*s == "1")
			}

			return types.ObjectValueMust(smbOperationTypes, vals)
		}),
		encode: func(v attr.Value, _ values) map[string]any {
			level := map[string]any{}

			for name, b := range v.(types.Object).Attributes() {
				for _, op := range smbOperations {
					if op.attr == name {
						level[op.key] = map[bool]string{false: "0", true: "1"}[b.(types.Bool).ValueBool()]
					}
				}
			}

			return map[string]any{"loglevel": level}
		},
	}
}

var transferLogSpec = &spec{
	typeName: "fileservice_transfer_log",
	id:       "transfer_log",
	kind:     "file transfer log settings",
	description: "File transfer logging (Control Panel > File Services > each service's Enable Transfer Log), which DSM's " +
		"Log Center shows. DSM's own TFTP page sets `tftp` together with `synology_fileservice_tftp`'s `log_enabled`; " +
		"they are separate settings in DSM.",
	lock:   dsmfileservice.APITransferLog,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.TransferLog, dsmfileservice.TransferLogLevels},
	fields: []field{
		boolField("smb", "cifs", "Whether SMB transfers are logged."),
		boolField("afp", "afp", "Whether AFP transfers are logged."),
		boolField("ftp", "ftp", "Whether FTP, FTPS and SFTP transfers are logged."),
		boolField("tftp", "tftp", "Whether TFTP transfers are logged."),
		boolField("file_station", "filestation", "Whether File Station transfers are logged."),
		boolField("webdav", "webdav", "Whether WebDAV transfers are logged."),
		smbOperationsField(),
	},
}

// NewFileServiceTransferLogResource returns the synology_fileservice_transfer_log resource.
func NewFileServiceTransferLogResource() resource.Resource {
	return &settingsResource{s: transferLogSpec}
}
