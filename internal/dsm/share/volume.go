package share

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Volume is one storage volume as SYNO.Core.Storage.Volume list reports it.
// Fields DSM did not return are nil.
type Volume struct {
	// Path is the volume path, such as /volume1.
	Path *string
	// FSType is the file system, such as btrfs or ext4.
	FSType *string
	// Attribute is generic for an ordinary volume, peta for a large one.
	Attribute *string
	// QuotaStatus is v1, v2 or incompatible: whether shared-folder quotas
	// are available.
	QuotaStatus *string
	// Status is normal for a healthy volume.
	Status   *string
	ReadOnly *bool
	Crashed  *bool
	// TotalBytes is the volume's size in bytes.
	TotalBytes *int64
}

// Volumes lists the internal volumes, cold-storage ones included, as the
// shared-folder dialog does. It never uses SYNO.Core.Storage.Volume get,
// which answers a missing volume with 117 (a transient code).
func Volumes(ctx context.Context, c *client.Client) ([]Volume, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodVolumeList, client.Params{
		"offset":   0,
		"limit":    -1,
		"location": "internal",
		"option":   "include_cold_storage",
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodVolumeList, data, "volumes")
	if err != nil {
		return nil, err
	}

	volumes := make([]Volume, 0, len(items))
	for _, item := range items {
		volumes = append(volumes, Volume{
			Path:        item.String("volume_path"),
			FSType:      item.String("fs_type"),
			Attribute:   item.String("volume_attribute"),
			QuotaStatus: item.String("volume_quota_status"),
			Status:      item.String("status"),
			ReadOnly:    item.Bool("readonly"),
			Crashed:     item.Bool("crashed"),
			TotalBytes:  item.Int("size_total_byte"),
		})
	}

	return volumes, nil
}

// FindVolume returns the volume whose path is exactly path, or found=false.
func FindVolume(ctx context.Context, c *client.Client, path string) (Volume, bool, error) {
	volumes, err := Volumes(ctx, c)
	if err != nil {
		return Volume{}, false, err
	}

	for _, v := range volumes {
		if v.Path != nil && *v.Path == path {
			return v, true, nil
		}
	}

	return Volume{}, false, nil
}

// Btrfs reports whether the volume's file system is btrfs.
func (v Volume) Btrfs() bool {
	return v.FSType != nil && *v.FSType == "btrfs"
}

// Problem returns why a shared folder cannot be written on v, or "": a volume
// that is read-only, crashed or not in the normal state.
func (v Volume) Problem() string {
	switch {
	case v.ReadOnly != nil && *v.ReadOnly:
		return "is read-only"
	case v.Crashed != nil && *v.Crashed:
		return "has crashed"
	case v.Status == nil || *v.Status != "normal":
		status := "unknown"
		if v.Status != nil {
			status = strconv.Quote(*v.Status)
		}

		return "is not in the normal state (status " + status + ")"
	}

	return ""
}

// TotalMB is the volume's size in MB (MiB), or -1 when DSM did not report it.
func (v Volume) TotalMB() int64 {
	if v.TotalBytes == nil {
		return -1
	}

	return *v.TotalBytes / (1024 * 1024)
}
