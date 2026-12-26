package fileservice

import (
	"context"
	"slices"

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
	id:       "time_machine",
	kind:     "Time Machine settings",
	description: "Time Machine over the network (Control Panel > File Services > Advanced > Bonjour Time Machine): which " +
		"protocols announce Time Machine and which shared folders Macs may back up to. DSM announces Time Machine with " +
		"Bonjour, which must be on (Control Panel > File Services > Advanced). When it turns Time Machine " +
		"over SMB on, DSM's own page also allows SMB3 and turns opportunistic locking, SMB2 leases and durable handles on; those " +
		"are settings of `synology_fileservice_smb`, and DSM takes `smb_enabled` without them. `shares` is authoritative: a " +
		"shared folder it does not list is removed from Time Machine, creating the resource refuses while DSM lists shared folders the configuration does not " +
		"(import instead), and an apply refuses when DSM's list changed after the plan.",
	lock:   dsmfileservice.APIServiceDiscovery,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.TimeMachine},
	fields: []field{
		boolField("smb_enabled", "enable_smb_time_machine", "Whether Time Machine is announced over SMB."),
		boolField("afp_enabled", "enable_afp_time_machine", "Whether Time Machine is announced over AFP."),
		{
			name: "shares",
			attr: shareSetAttr("The shared folders Macs may back up to.", true),
			decode: func(o dsm.Object) (attr.Value, error) {
				names, err := dsmfileservice.TimeMachineShares(o)
				if err != nil {
					return nil, err
				}

				return setOfStrings(names), nil
			},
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
			entries: stringSet,
		},
		{
			name:   "disabled_shares",
			attr:   shareSetAttr("Shared folders DSM lists as unavailable for Time Machine.", false),
			decode: lenient(func(o dsm.Object) attr.Value { return decodeStrings(o, "time_machine_disable_shares") }),
		},
	},
	prepare: func(ctx context.Context, c *client.Client, want values, cur reading) error {
		v, ok := want["shares"]
		if !ok || cur.vals["shares"].Equal(v) {
			return nil
		}

		existing, err := dsmshare.Names(ctx, c)
		if err != nil {
			return err
		}

		for _, name := range stringSet(v) {
			if !slices.Contains(existing, name) {
				return kit.Problemf("DSM has no shared folder named %q.", name)
			}
		}

		return nil
	},
}

// NewFileServiceTimeMachineResource returns the synology_fileservice_time_machine resource.
func NewFileServiceTimeMachineResource() resource.Resource {
	return &settingsResource{s: timeMachineSpec}
}
