package fileservice

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

// nfsLock is held by both NFS resources: both restart DSM's NFS service, and
// both NFS gets show the advanced settings.
const nfsLock = "nfs"

var nfsProtocols = []string{"nfs3", "nfs4", "nfs4.1"}

// nfsProtocol names an NFS version from DSM's major/minor pair.
func nfsProtocol(v4 bool, minor int64) string {
	switch {
	case !v4:
		return "nfs3"
	case minor >= 1:
		return "nfs4.1"
	default:
		return "nfs4"
	}
}

var nfsSpec = &spec{
	typeName: "fileservice_nfs",
	group:    "nfs",
	kind:     "NFS service",
	description: "The NFS service (Control Panel > File Services > NFS). Shared folders are exported through their NFS " +
		"permissions; the advanced settings are `synology_fileservice_nfs_advanced`.",
	lock:   nfsLock,
	budget: serviceBudget,
	parts:  []part{{group: dsmfileservice.NFS, always: []string{"enable_nfs"}}},
	fields: []field{
		boolField("enabled", 0, "enable_nfs", "Whether the NFS service runs."),
		{
			name: "max_protocol", part: 0,
			attr: stringAttr("The highest NFS version DSM serves: `nfs3`, `nfs4` or `nfs4.1`. DSM serves NFSv3 always. "+
				"`nfs4.1` needs a DSM that supports it (`max_supported_protocol`).", true),
			decode: func(o dsm.Object) attr.Value {
				v4, minor := o.Bool("enable_nfs_v4"), o.Int("enabled_minor_ver")
				if v4 == nil {
					return types.StringNull()
				}

				m := int64(0)
				if minor != nil {
					m = *minor
				}

				return types.StringValue(nfsProtocol(*v4, m))
			},
			encode: func(v attr.Value, _ values) map[string]any {
				switch v.(types.String).ValueString() {
				case "nfs4":
					return map[string]any{"enable_nfs_v4": true, "enabled_minor_ver": 0}
				case "nfs4.1":
					return map[string]any{"enable_nfs_v4": true, "enabled_minor_ver": 1}
				default:
					return map[string]any{"enable_nfs_v4": false, "enabled_minor_ver": 0}
				}
			},
			check: func(v attr.Value) string {
				s := v.(types.String).ValueString()
				for _, p := range nfsProtocols {
					if p == s {
						return ""
					}
				}

				return fmt.Sprintf("%q is not one of nfs3, nfs4, nfs4.1.", s)
			},
		},
		{
			name: "max_supported_protocol", part: 0,
			attr: stringAttr("The highest NFS version this DSM supports.", false),
			decode: func(o dsm.Object) attr.Value {
				major, minor := o.Int("support_major_ver"), o.Int("support_minor_ver")
				if major == nil {
					return types.StringNull()
				}

				m := int64(0)
				if minor != nil {
					m = *minor
				}

				return types.StringValue(nfsProtocol(*major >= 4, m))
			},
		},
		roBool("encrypted_share_supported", 0, "support_encrypt_share", "Whether DSM can export encrypted shared folders over NFS."),
	},
	prepare: func(_ context.Context, _ *client.Client, want values, cur reading, _ bool) error {
		v, ok := want["max_protocol"].(types.String)
		if !ok {
			return nil
		}

		have, _ := cur.vals["max_supported_protocol"].(types.String)
		if indexOf(nfsProtocols, v.ValueString()) > indexOf(nfsProtocols, have.ValueString()) {
			return problem("This DSM supports NFS up to %s; max_protocol %s is not available.", have.ValueString(), v.ValueString())
		}

		return nil
	},
}

func indexOf(list []string, s string) int {
	for i, v := range list {
		if v == s {
			return i
		}
	}

	return -1
}

// NewFileServiceNFSResource returns the synology_fileservice_nfs resource.
func NewFileServiceNFSResource() resource.Resource { return newSettings(nfsSpec)() }
