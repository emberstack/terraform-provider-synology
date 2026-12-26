package share

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// validVolumePath reports whether s has the form of a volume path: absolute,
// without a trailing slash, ".." or a backslash.
func validVolumePath(s string) bool {
	return strings.HasPrefix(s, "/") && !strings.HasSuffix(s, "/") && !strings.Contains(s, "..") && !strings.Contains(s, `\`)
}

// checkCompression refuses compression on a shared folder without copy-on-write,
// which DSM refuses with a generic error.
func checkCompression(compression, copyOnWrite types.Bool, diags *diag.Diagnostics) {
	if compression.ValueBool() && kit.Known(copyOnWrite) && !copyOnWrite.ValueBool() {
		diags.AddAttributeError(path.Root("compression"), "Compression needs copy-on-write",
			"DSM refuses compression on a shared folder with copy_on_write = false. Set copy_on_write to true too, or do not turn compression on.")
	}
}

// checkVolume checks, before anything is written, that the volume exists and is
// writable, and that the settings the configuration changes from state (empty on
// create) fit it. A value unknown now is checked by the plan Terraform makes
// again at apply. It reads SYNO.Core.Storage.Volume list, never get, whose answer
// for a missing volume is a transient code.
func (r *shareResource) checkVolume(ctx context.Context, config, state shareResourceModel, diags *diag.Diagnostics) {
	if r.data == nil || r.data.Client == nil || !kit.Known(config.Volume) {
		return
	}

	volume := config.Volume.ValueString()

	v, found, err := dsmstorage.FindVolume(ctx, r.data.Client, volume)
	if err != nil {
		kit.AddError(diags, "Reading DSM volumes", err)
		return
	}

	if !found {
		diags.AddAttributeError(path.Root("volume"), "Volume not found",
			fmt.Sprintf("DSM has no volume %q (Storage Manager lists the volumes it has), so no shared folder can live there.", volume))
		return
	}

	if why := unwritable(v); why != "" {
		diags.AddAttributeError(path.Root("volume"), "Volume cannot take shared-folder changes",
			fmt.Sprintf("Volume %q %s, so DSM cannot create or change a shared folder on it. Repair it in Storage Manager first.", volume, why))
		return
	}

	checkSettingsFit(v, volume, config, state, diags)
}

// unwritable returns why a shared folder cannot be written on v, or "". A volume
// whose status DSM does not report is taken as writable.
func unwritable(v dsmstorage.Volume) string {
	switch {
	case v.ReadOnly != nil && *v.ReadOnly:
		return "is read-only"
	case v.Crashed != nil && *v.Crashed:
		return "has crashed"
	case v.Status != nil && *v.Status != "normal":
		return "is not in the normal state (status " + strconv.Quote(*v.Status) + ")"
	}

	return ""
}

// checkSettingsFit checks the btrfs settings the configuration turns on, or
// changes, against volume v. One that state already has, or that the
// configuration leaves out, is DSM's own and never fails another change.
func checkSettingsFit(v dsmstorage.Volume, volume string, config, state shareResourceModel, diags *diag.Diagnostics) {
	copyOnWrite := changedBool(config.CopyOnWrite, state.CopyOnWrite) && config.CopyOnWrite.ValueBool()
	compression := changedBool(config.Compression, state.Compression) && config.Compression.ValueBool()
	quota := changedInt(config.QuotaMB, state.QuotaMB) && config.QuotaMB.ValueInt64() != 0

	if !v.Btrfs() {
		for _, a := range []struct {
			name string
			on   bool
		}{{"copy_on_write", copyOnWrite}, {"compression", compression}, {"quota_mb", quota}} {
			if a.on {
				diags.AddAttributeError(path.Root(a.name), "Setting needs a btrfs volume",
					fmt.Sprintf("Volume %q is not btrfs, and DSM offers %s on btrfs volumes only. Leave it out of the configuration.", volume, a.name))
			}
		}

		return
	}

	if compression && v.Attribute != nil && *v.Attribute != "generic" {
		diags.AddAttributeError(path.Root("compression"), "Compression is not available on this volume",
			fmt.Sprintf("DSM offers compression only on ordinary btrfs volumes, and volume %q is not one.", volume))
	}

	if quota && v.QuotaStatus != nil && *v.QuotaStatus == "incompatible" {
		diags.AddAttributeError(path.Root("quota_mb"), "Quota is not available on this volume",
			fmt.Sprintf("DSM reports shared-folder quotas as incompatible on volume %q.", volume))
	}
}

// sendable returns the settings a create sends: s, without the btrfs settings
// that are off when the volume is not btrfs. It reads the volume only when s has
// one.
func sendable(ctx context.Context, c *client.Client, s dsmshare.Settings) (dsmshare.Settings, error) {
	copyOnWriteOff := s.CopyOnWrite != nil && !*s.CopyOnWrite
	compressionOff := s.Compression != nil && !*s.Compression
	noQuota := s.QuotaMB != nil && *s.QuotaMB == 0

	if !copyOnWriteOff && !compressionOff && !noQuota {
		return s, nil
	}

	v, found, err := dsmstorage.FindVolume(ctx, c, s.Volume)
	if err != nil || !found || v.Btrfs() {
		return s, err
	}

	if copyOnWriteOff {
		s.CopyOnWrite = nil
	}

	if compressionOff {
		s.Compression = nil
	}

	if noQuota {
		s.QuotaMB = nil
	}

	return s, nil
}
