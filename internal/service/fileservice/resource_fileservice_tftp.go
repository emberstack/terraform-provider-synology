package fileservice

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var tftpSpec = &spec{
	typeName: "fileservice_tftp",
	id:       "tftp",
	kind:     "TFTP service",
	description: "The TFTP service (Control Panel > File Services > Advanced > TFTP). DSM never clears the root folder once " +
		"one is set (it clears it itself when the folder's shared folder is deleted), so destroying the resource, or " +
		"turning TFTP off, leaves it.",
	lock:   dsmfileservice.APITFTP,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.TFTP},
	fields: []field{
		boolField("enabled", "enable", "Whether the TFTP service runs. DSM needs `root_folder` to turn it on."),
		{
			name: "root_folder",
			attr: stringAttr("The folder TFTP clients see, as a NAS path such as `/share/tftp`; it must exist. Empty while DSM has none.", true),
			decode: lenient(func(o dsm.Object) attr.Value {
				s := o.String("root_path")
				switch {
				case s == nil:
					return types.StringNull()
				case *s == "":
					return types.StringValue("")
				default:
					return types.StringValue("/" + *s)
				}
			}),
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
		enumField("permission", "permission", "What TFTP clients may do.", option{"read_only", "r"}, option{"read_write", "rw"}),
		// DSM refuses anything but an IPv4 address (6012).
		stringField("allowed_clients_start", "startip", "The first IPv4 address allowed to connect; `0.0.0.0` with `255.255.255.255` as the end allows every client.", ipv4Check),
		stringField("allowed_clients_end", "endip", "The last IPv4 address allowed to connect.", ipv4Check),
		boolField("log_enabled", "enable_log", "Whether the TFTP service logs transfers. DSM's own page sets it together with "+
			"`synology_fileservice_transfer_log`'s `tftp`; they are separate settings in DSM."),
		intField("timeout", "timeout", "Seconds DSM waits for a client before resending; DSM's UI offers 1 to 255.", rangeCheck(0, 1<<31-1)),
	},
	// DSM refuses to turn TFTP on without a root folder (6006), but shows it
	// as on from then on and refuses every other TFTP change.
	prepare: func(_ context.Context, _ *client.Client, want values, cur reading) error {
		on, _ := want["enabled"].(types.Bool)

		root, ok := want["root_folder"].(types.String)
		if !ok {
			root, _ = cur.vals["root_folder"].(types.String)
		}

		if on.ValueBool() && root.ValueString() == "" {
			return kit.Problemf("TFTP cannot run without a root folder, and DSM has none; set root_folder")
		}

		return nil
	},
}

// NewFileServiceTFTPResource returns the synology_fileservice_tftp resource.
func NewFileServiceTFTPResource() resource.Resource { return &settingsResource{s: tftpSpec} }
