package share

import (
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
)

func TestValidVolumePath(t *testing.T) {
	t.Parallel()

	for s, want := range map[string]bool{
		"/volume1": true, "/volumeUSB1/usbshare": true,
		"": false, "volume1": false, "/volume1/": false, "/volume1/../x": false, `/volume1\x`: false,
	} {
		if got := validVolumePath(s); got != want {
			t.Errorf("validVolumePath(%q) = %v, want %v", s, got, want)
		}
	}
}

func TestUnwritable(t *testing.T) {
	t.Parallel()

	yes, normal, degraded, optimizing := true, "normal", "degrade", "background_optimizing"

	for name, c := range map[string]struct {
		volume dsmstorage.Volume
		want   string
	}{
		"healthy":                {dsmstorage.Volume{Status: &normal}, ""},
		"status not reported":    {dsmstorage.Volume{}, ""},
		"read-only":              {dsmstorage.Volume{Status: &normal, ReadOnly: &yes}, "is read-only"},
		"crashed":                {dsmstorage.Volume{Status: &normal, Crashed: &yes}, "has crashed"},
		"background optimizing":  {dsmstorage.Volume{Status: &optimizing}, ""},
		"degraded":               {dsmstorage.Volume{Status: &degraded}, ""},
		"degraded and read-only": {dsmstorage.Volume{Status: &degraded, ReadOnly: &yes}, "is read-only"},
	} {
		if got := unwritable(c.volume); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestCheckCompression(t *testing.T) {
	t.Parallel()

	on, off := types.BoolValue(true), types.BoolValue(false)

	for name, c := range map[string]struct {
		compression, copyOnWrite types.Bool
		refused                  bool
	}{
		"both on":               {on, on, false},
		"without copy-on-write": {on, off, true},
		"copy-on-write unset":   {on, types.BoolNull(), false},
		"copy-on-write unknown": {on, types.BoolUnknown(), false},
		"both off":              {off, off, false},
		"compression unset":     {types.BoolNull(), off, false},
	} {
		var diags diag.Diagnostics
		if checkCompression(c.compression, c.copyOnWrite, &diags); diags.HasError() != c.refused {
			t.Errorf("%s: %v, want refused %v", name, diags, c.refused)
		}
	}
}

// TestCheckSettingsFit: only a setting that the configuration turns on, or
// changes, is judged against the volume.
func TestCheckSettingsFit(t *testing.T) {
	t.Parallel()

	const (
		needsBtrfs    = "Setting needs a btrfs volume"
		noCompression = "Compression is not available on this volume"
		noQuota       = "Quota is not available on this volume"
	)

	ext4, btrfs, generic, peta, v2, incompatible, size := "ext4", "btrfs", "generic", "peta", "v2", "incompatible", int64(1<<30)
	on, off, quota := types.BoolValue(true), types.BoolValue(false), types.Int64Value

	other := dsmstorage.Volume{FSType: &ext4}
	ordinary := dsmstorage.Volume{FSType: &btrfs, Attribute: &generic, QuotaStatus: &v2, SizeBytes: &size}
	limited := dsmstorage.Volume{FSType: &btrfs, Attribute: &peta, QuotaStatus: &incompatible, SizeBytes: &size}

	for name, c := range map[string]struct {
		volume        dsmstorage.Volume
		config, state shareResourceModel
		want          []string
	}{
		"ext4, nothing set":        {volume: other},
		"ext4, all on":             {volume: other, config: shareResourceModel{CopyOnWrite: on, Compression: on, QuotaMB: quota(10)}, want: []string{needsBtrfs, needsBtrfs, needsBtrfs}},
		"ext4, all off":            {volume: other, config: shareResourceModel{CopyOnWrite: off, Compression: off, QuotaMB: quota(0)}},
		"btrfs, all on":            {volume: ordinary, config: shareResourceModel{CopyOnWrite: on, Compression: on, QuotaMB: quota(1023)}},
		"attribute not reported":   {volume: dsmstorage.Volume{FSType: &btrfs}, config: shareResourceModel{Compression: on, QuotaMB: quota(10)}},
		"peta compression":         {volume: limited, config: shareResourceModel{Compression: on}, want: []string{noCompression}},
		"incompatible quota":       {volume: limited, config: shareResourceModel{QuotaMB: quota(10)}, want: []string{noQuota}},
		"quota of the volume size": {volume: ordinary, config: shareResourceModel{QuotaMB: quota(1024)}},
		"unchanged quota": {
			volume: limited,
			config: shareResourceModel{QuotaMB: quota(10), HideUnreadable: on},
			state:  shareResourceModel{QuotaMB: quota(10)},
		},
		"quota kept, compression changed": {
			volume: limited,
			config: shareResourceModel{QuotaMB: quota(4096), Compression: on},
			state:  shareResourceModel{QuotaMB: quota(4096), Compression: off},
			want:   []string{noCompression},
		},
	} {
		var diags diag.Diagnostics
		checkSettingsFit(c.volume, "/volume1", c.config, c.state, &diags)

		var got []string
		for _, d := range diags {
			got = append(got, d.Summary())
		}

		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
