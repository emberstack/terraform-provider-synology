package security

import (
	"context"
	"maps"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

const autoBlockGroup = "autoblock"

// autoBlockLimits are the settings DSM keeps only while Auto Block is on.
var autoBlockLimits = []string{"attempts", "within_minutes", "expire_days"}

// NewSecurityAutoBlockResource returns the synology_security_autoblock
// resource.
func NewSecurityAutoBlockResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "security_autoblock",
		Group:    autoBlockGroup,
		Kind:     "Auto Block settings",
		Description: "DSM's Auto Block (Control Panel > Security > Protection): blocks an address after too many failed sign-ins. " +
			"DSM keeps the attempts, window and expiry only while Auto Block is on, so changing them needs `enabled = true`; " +
			"while it is off, DSM shows its defaults. " +
			"While it is on, failed sign-ins from the address Terraform connects from can block Terraform too; put that address " +
			"on the allow list with `synology_security_autoblock_entry`.",
		Lock: autoBlockGroup,
		Settings: []settingsgroup.Setting{
			{Name: "enabled", Kind: settingsgroup.Bool, Description: "Whether Auto Block is on."},
			{Name: "attempts", Kind: settingsgroup.Int, Description: "How many failed sign-ins block an address, 1 to 99999."},
			{Name: "within_minutes", Kind: settingsgroup.Int, Description: "The window, in minutes, in which `attempts` failed " +
				"sign-ins block an address, 1 to 99999."},
			{Name: "expire_days", Kind: settingsgroup.Int, Description: "How many days a block lasts, 1 to 999; 0 keeps blocked " +
				"addresses blocked until they are removed from the block list."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			s, err := dsmsecurity.GetAutoBlock(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.BoolValue(v, "enabled", s.Enabled)
			settingsgroup.IntValue(v, "attempts", s.Attempts)
			settingsgroup.IntValue(v, "within_minutes", s.WithinMinutes)
			settingsgroup.IntValue(v, "expire_days", s.ExpireDays)

			return v, nil
		},
		// DSM wants every setting in one write: DSM's own, with the changed
		// ones in their place.
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
			all := maps.Clone(current)
			maps.Copy(all, changed)

			return dsmsecurity.SetAutoBlock(ctx, c, dsmsecurity.AutoBlock{
				Enabled:       settingsgroup.BoolOf(all, "enabled"),
				Attempts:      settingsgroup.IntOf(all, "attempts"),
				WithinMinutes: settingsgroup.IntOf(all, "within_minutes"),
				ExpireDays:    settingsgroup.IntOf(all, "expire_days"),
			})
		},
		Check:    checkAutoBlockOn,
		Validate: validateAutoBlock,
	})
}

// checkAutoBlockOn refuses a change of a limit unless Auto Block is, or is
// being turned, on: otherwise DSM answers success and stores nothing.
func checkAutoBlockOn(current, want settingsgroup.Values) error {
	enabled := settingsgroup.BoolOf(want, "enabled")
	if enabled == nil {
		enabled = settingsgroup.BoolOf(current, "enabled")
	}

	if dsm.Deref(enabled) {
		return nil
	}

	for _, name := range autoBlockLimits {
		if kit.Differs(settingsgroup.IntOf(want, name), settingsgroup.IntOf(current, name)) {
			return kit.Problemf("DSM keeps attempts, within_minutes and expire_days only while Auto Block is on; configure enabled = true to change them")
		}
	}

	return nil
}

func validateAutoBlock(want settingsgroup.Values, diags *diag.Diagnostics) {
	kit.CheckBetween(diags, path.Root("attempts"), settingsgroup.IntOf(want, "attempts"), 1, 99999)
	kit.CheckBetween(diags, path.Root("within_minutes"), settingsgroup.IntOf(want, "within_minutes"), 1, 99999)
	kit.CheckBetween(diags, path.Root("expire_days"), settingsgroup.IntOf(want, "expire_days"), 0, 999)

	if enabled := settingsgroup.BoolOf(want, "enabled"); enabled == nil || *enabled {
		return
	}

	for _, name := range autoBlockLimits {
		if _, configured := want[name]; configured {
			diags.AddAttributeError(path.Root(name), name+" needs enabled = true",
				"DSM keeps "+name+" only while Auto Block is on, and ignores it otherwise; leave it unset with enabled = false.")
		}
	}
}
