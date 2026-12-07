package fileservice

import (
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var tftpSpec = &spec{
	typeName: "fileservice_tftp",
	group:    "tftp",
	kind:     "TFTP service",
	description: "The TFTP service (Control Panel > File Services > Advanced > TFTP). DSM never clears the root folder once " +
		"one is set (it clears it itself when the folder's shared folder is deleted), so destroying the resource, or " +
		"turning TFTP off, leaves it.",
	lock:   dsmfileservice.APITFTP,
	budget: readBackBudget,
	parts:  []part{{group: dsmfileservice.TFTP}},
	fields: []field{
		boolField("enabled", 0, "enable", "Whether the TFTP service runs. DSM needs `root_folder` to turn it on."),
		{
			name: "root_folder", part: 0,
			attr: stringAttr("The folder TFTP clients see, as a NAS path such as `/share/tftp`; it must exist. Empty while DSM has none.", true),
			decode: func(o dsm.Object) attr.Value {
				s := o.String("root_path")
				switch {
				case s == nil:
					return types.StringNull()
				case *s == "":
					return types.StringValue("")
				default:
					return types.StringValue("/" + *s)
				}
			},
			// DSM stores the folder without its leading slash.
			encode: func(v attr.Value, _ values) map[string]any {
				return map[string]any{"root_path": strings.TrimPrefix(v.(types.String).ValueString(), "/")}
			},
			check: func(v attr.Value) string {
				p := v.(types.String).ValueString()
				if why := client.CheckNASPath(p); why != "" {
					return "The root folder " + why + "."
				}

				return ""
			},
		},
		enumField("permission", 0, "permission", "What TFTP clients may do.", option{"read_only", "r"}, option{"read_write", "rw"}),
		stringField("allowed_clients_start", 0, "startip", "The first IPv4 address allowed to connect; `0.0.0.0` with `255.255.255.255` as the end allows every client.", ipv4Check),
		stringField("allowed_clients_end", 0, "endip", "The last IPv4 address allowed to connect.", ipv4Check),
		boolField("log_enabled", 0, "enable_log", "Whether the TFTP service logs transfers. DSM's own page sets it together with "+
			"`synology_fileservice_transfer_log`'s `tftp`; they are separate settings in DSM."),
		intField("timeout", 0, "timeout", "Seconds DSM waits for a client before resending, 1 to 255.", 1, 255),
	},
}

// NewFileServiceTFTPResource returns the synology_fileservice_tftp resource.
func NewFileServiceTFTPResource() resource.Resource { return newSettings(tftpSpec)() }
