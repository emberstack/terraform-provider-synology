package fileservice

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var ftpSecuritySpec = &spec{
	typeName: "fileservice_ftp_security",
	id:       "ftp_security",
	kind:     "FTP security settings",
	description: "Who may use FTP and where they are confined (Control Panel > File Services > FTP > General > Advanced " +
		"Settings). Which users are confined to which folder is `synology_fileservice_ftp_chroot_rules`.",
	lock:   dsmfileservice.APIFTPSecurity,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.FTPSecurity},
	fields: []field{
		boolField("chroot_users", "user_chroot", "Whether FTP users are confined to the folders `synology_fileservice_ftp_chroot_rules` gives them."),
		boolField("anonymous", "anonymous", "Whether anonymous FTP sign-in is allowed."),
		{
			name: "anonymous_root_share",
			attr: stringAttr("The shared folder anonymous users are confined to, or empty to show them every shared folder they may read. "+
				"It must be one DSM offers for anonymous FTP; DSM does not offer every shared folder (a new one is not).", true),
			decode: lenient(func(o dsm.Object) attr.Value {
				on, share := o.Bool("anonymous_chroot"), o.String("anonymous_chroot_share")
				switch {
				case on == nil:
					return types.StringNull()
				case !*on || share == nil:
					return types.StringValue("")
				default:
					return types.StringValue(*share)
				}
			}),
			// Without a folder the flag alone turns the confinement off; DSM
			// was never seen to take an empty folder name.
			encode: func(v attr.Value, _ values) map[string]any {
				s := v.(types.String).ValueString()
				if s == "" {
					return map[string]any{"anonymous_chroot": false}
				}

				return map[string]any{"anonymous_chroot": true, "anonymous_chroot_share": s}
			},
			check: func(v attr.Value) string {
				if s := v.(types.String).ValueString(); s != "" {
					return shareNameCheck(s)
				}

				return ""
			},
		},
		boolField("apply_default_umask", "enable_umask", "Whether DSM's default UNIX permission mask applies to files uploaded over FTP."),
	},
	prepare: func(ctx context.Context, c *client.Client, want values, cur reading) error {
		v, ok := want["anonymous_root_share"].(types.String)
		if !ok || v.ValueString() == "" || cur.vals["anonymous_root_share"].Equal(v) {
			return nil
		}

		shares, err := dsmfileservice.FTPShares(ctx, c)
		if err != nil {
			return err
		}

		if !slices.Contains(shares, v.ValueString()) {
			return kit.Problemf("Anonymous FTP users cannot be confined to %q: DSM does not offer it for anonymous FTP. DSM offers %s; "+
				"its own page (Control Panel > File Services > FTP > Advanced Settings) lists the same.", v.ValueString(), offered(shares))
		}

		return nil
	},
}

func offered(shares []string) string {
	if len(shares) == 0 {
		return "none"
	}

	return strings.Join(shares, ", ")
}

// NewFileServiceFTPSecurityResource returns the synology_fileservice_ftp_security resource.
func NewFileServiceFTPSecurityResource() resource.Resource {
	return &settingsResource{s: ftpSecuritySpec}
}
