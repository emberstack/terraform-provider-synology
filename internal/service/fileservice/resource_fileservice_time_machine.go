package fileservice

import (
	"context"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

func shareSetAttr(desc string, managed bool) schema.SetAttribute {
	return schema.SetAttribute{
		Description: desc, ElementType: types.StringType, Optional: managed, Computed: true,
		PlanModifiers: []planmodifier.Set{kit.KeepUnset()},
	}
}

var timeMachineSpec = &spec{
	typeName: "fileservice_time_machine",
	group:    "time_machine",
	kind:     "Time Machine settings",
	description: "Time Machine over the network (Control Panel > File Services > Advanced > Bonjour Time Machine): which " +
		"protocols announce Time Machine and which shared folders Macs may back up to. DSM announces Time Machine with " +
		"Bonjour, which must be on (Control Panel > File Services > Advanced). For SMB, the provider refuses to turn it on unless " +
		"`synology_fileservice_smb` allows SMB3 with opportunistic locking, SMB2 leases and durable handles, as DSM's own page " +
		"sets them; make this resource depend on that one. `shares` is authoritative: a shared folder it does not list is " +
		"removed from Time Machine, creating the resource refuses while DSM lists shared folders the configuration does not " +
		"(import instead), and an apply refuses when DSM's list changed after the plan.",
	lock:   dsmfileservice.APIServiceDiscovery,
	budget: readBackBudget,
	parts:  []part{{group: dsmfileservice.TimeMachine}},
	fields: []field{
		boolField("smb_enabled", 0, "enable_smb_time_machine", "Whether Time Machine is announced over SMB."),
		boolField("afp_enabled", 0, "enable_afp_time_machine", "Whether Time Machine is announced over AFP."),
		{
			name: "shares", part: 0, authoritative: true,
			attr:   shareSetAttr("The shared folders Macs may back up to.", true),
			decode: func(o dsm.Object) attr.Value { return decodeStrings(o, "time_machine_shares") },
			encode: func(v attr.Value, _ values) map[string]any {
				names := stringSet(v)
				if names == nil {
					names = []string{}
				}

				return map[string]any{"time_machine_shares": names}
			},
			check: func(v attr.Value) string {
				for _, s := range stringSet(v) {
					if why := shareNameCheck(s); why != "" {
						return why
					}
				}

				return ""
			},
		},
		{
			name: "disabled_shares", part: 0,
			attr:   shareSetAttr("Shared folders DSM lists as unavailable for Time Machine.", false),
			decode: func(o dsm.Object) attr.Value { return decodeStrings(o, "time_machine_disable_shares") },
		},
	},
	prepare: func(ctx context.Context, c *client.Client, want values, cur reading, creating bool) error {
		if v, ok := want["shares"]; ok {
			names := stringSet(v)

			if creating {
				var extra []string

				for _, s := range stringSet(cur.vals["shares"]) {
					if !slices.Contains(names, s) {
						extra = append(extra, s)
					}
				}

				if len(extra) > 0 {
					return problem("DSM already offers Time Machine on %s, which the configuration does not list. A new resource cannot "+
						"show their removal in its plan; import the resource with the ID time_machine instead, or add them to shares.",
						strings.Join(extra, ", "))
				}
			}

			for _, s := range names {
				if _, found, err := dsmshare.Find(ctx, c, s); err != nil {
					return err
				} else if !found {
					return problem("DSM has no shared folder named %q.", s)
				}
			}
		}

		if on, ok := want["smb_enabled"].(types.Bool); ok && on.ValueBool() && !cur.vals["smb_enabled"].Equal(on) {
			smb, err := dsmfileservice.Get(ctx, c, dsmfileservice.SMB)
			if err != nil {
				return err
			}

			var missing []string

			if p := smb.Int("smb_max_protocol"); p == nil || *p < 3 {
				missing = append(missing, `max_protocol = "smb3"`)
			}

			for key, name := range map[string]string{
				"enable_op_lock":         "opportunistic_locking",
				"enable_smb2_leases":     "smb2_leases",
				"enable_durable_handles": "durable_handles",
			} {
				if b := smb.Bool(key); b == nil || !*b {
					missing = append(missing, name+" = true")
				}
			}

			if b := smb.Bool("enable_samba"); b == nil || !*b {
				missing = append(missing, "enabled = true")
			}

			if len(missing) > 0 {
				slices.Sort(missing)

				return problem("Time Machine over SMB needs these synology_fileservice_smb settings: %s.", strings.Join(missing, ", "))
			}
		}

		return nil
	},
}

// NewFileServiceTimeMachineResource returns the synology_fileservice_time_machine resource.
func NewFileServiceTimeMachineResource() resource.Resource { return newSettings(timeMachineSpec)() }
