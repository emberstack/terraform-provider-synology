package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Volume is one volume. Path is always set; other fields DSM did not return
// are nil.
type Volume struct {
	// Path is the volume's mount path, such as /volume1.
	Path        string
	ID          *int64
	DisplayName *string
	Description *string
	// FSType is the file system, such as btrfs or ext4.
	FSType    *string
	Status    *string
	RAIDType  *string
	Location  *string
	PoolPath  *string
	SizeBytes *int64
	FreeBytes *int64
	Encrypted *bool
	ReadOnly  *bool
	Crashed   *bool
	Deduped   *bool
	// Attribute is generic for an ordinary volume, peta for a large one.
	Attribute *string
	// QuotaStatus is v1, v2 or incompatible: whether shared-folder quotas
	// are available.
	QuotaStatus *string
}

// Btrfs reports whether the volume's file system is btrfs.
func (v Volume) Btrfs() bool {
	return v.FSType != nil && *v.FSType == "btrfs"
}

// SizeMB is the volume's size in MB (MiB), or -1 when DSM did not report it.
func (v Volume) SizeMB() int64 {
	if v.SizeBytes == nil {
		return -1
	}

	return *v.SizeBytes / (1024 * 1024)
}

// Pool is one storage pool, read leniently: DSM 7.4.1 on a virtual DSM has
// none, so these keys are unrecorded.
type Pool struct {
	ID          string
	Description *string
	Status      *string
	RAIDType    *string
	SizeBytes   *int64
	UsedBytes   *int64
}

// Disk is one drive, read leniently: DSM 7.4.1 on a virtual DSM has none, so
// these keys are unrecorded.
type Disk struct {
	ID        string
	Name      *string
	Device    *string
	Model     *string
	Vendor    *string
	Firmware  *string
	Type      *string
	Status    *string
	SizeBytes *int64
}

// Volumes returns every internal volume, sorted by path. It never uses
// SYNO.Core.Storage.Volume get, which answers a missing volume with 117, a code
// the client treats as transient.
func Volumes(ctx context.Context, c *client.Client) ([]Volume, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodVolumeList, client.Params{
		"offset": 0, "limit": -1, "location": "internal", "option": "include_cold_storage",
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodVolumeList, data, "volumes")
	if err != nil {
		return nil, err
	}

	out := make([]Volume, 0, len(items))

	for _, o := range items {
		p := o.String("volume_path")
		if p == nil || *p == "" {
			return nil, &client.UnexpectedReplyError{API: MethodVolumeList.API, Method: MethodVolumeList.Name, What: "a volume lacks its volume_path"}
		}

		out = append(out, Volume{
			Path:        *p,
			ID:          o.Int("volume_id"),
			DisplayName: o.String("display_name"),
			Description: o.String("description"),
			FSType:      o.String("fs_type"),
			Status:      o.String("status"),
			RAIDType:    o.String("raid_type"),
			Location:    o.String("location"),
			PoolPath:    o.String("pool_path"),
			SizeBytes:   o.Int("size_total_byte"),
			FreeBytes:   o.Int("size_free_byte"),
			Encrypted:   o.Bool("is_encrypted"),
			ReadOnly:    o.Bool("readonly"),
			Crashed:     o.Bool("crashed"),
			Deduped:     o.Bool("deduped"),
			Attribute:   o.String("volume_attribute"),
			QuotaStatus: o.String("volume_quota_status"),
		})
	}

	slices.SortFunc(out, func(a, b Volume) int { return strings.Compare(a.Path, b.Path) })

	return out, nil
}

// FindVolume returns the volume at path, or found=false.
func FindVolume(ctx context.Context, c *client.Client, path string) (Volume, bool, error) {
	volumes, err := Volumes(ctx, c)
	if err != nil {
		return Volume{}, false, err
	}

	for _, v := range volumes {
		if v.Path == path {
			return v, true, nil
		}
	}

	return Volume{}, false, nil
}

// array reads the array under key of m's reply object, which must be there.
func array(ctx context.Context, c *client.Client, m client.Method, key string) ([]dsm.Object, error) {
	var top dsm.Object

	if err := c.Call(ctx, m, client.Params{"offset": 0, "limit": -1}, &top); err != nil {
		return nil, err
	}

	return dsm.DecodeArray(m, top[key])
}

// id reads an item's id, a string or an integer.
func id(o dsm.Object, key string) string {
	if s := o.String(key); s != nil {
		return *s
	}

	if n := o.Int(key); n != nil {
		return strconv.FormatInt(*n, 10)
	}

	return ""
}

// sizes reads {total, used} sizes, given as numbers or decimal strings.
func sizes(o dsm.Object, key string) (*int64, *int64) {
	var size dsm.Object
	if raw, ok := o[key]; !ok || json.Unmarshal(raw, &size) != nil || size == nil {
		return nil, nil
	}

	return size.Int("total"), size.Int("used")
}

// Pools returns every storage pool, sorted by id.
func Pools(ctx context.Context, c *client.Client) ([]Pool, error) {
	items, err := array(ctx, c, MethodPoolList, "pools")
	if err != nil {
		return nil, err
	}

	out := make([]Pool, 0, len(items))

	for _, o := range items {
		total, used := sizes(o, "size")
		raid := o.String("device_type")
		if raid == nil {
			raid = o.String("raidType")
		}

		out = append(out, Pool{
			ID:          id(o, "id"),
			Description: o.String("desc"),
			Status:      o.String("status"),
			RAIDType:    raid,
			SizeBytes:   total,
			UsedBytes:   used,
		})
	}

	slices.SortFunc(out, func(a, b Pool) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}

// Disks returns every drive, sorted by id.
func Disks(ctx context.Context, c *client.Client) ([]Disk, error) {
	items, err := array(ctx, c, MethodDiskList, "disks")
	if err != nil {
		return nil, err
	}

	out := make([]Disk, 0, len(items))

	for _, o := range items {
		out = append(out, Disk{
			ID:        id(o, "id"),
			Name:      o.String("name"),
			Device:    o.String("device"),
			Model:     o.String("model"),
			Vendor:    o.String("vendor"),
			Firmware:  o.String("firm"),
			Type:      o.String("diskType"),
			Status:    o.String("status"),
			SizeBytes: o.Int("size_total"),
		})
	}

	slices.SortFunc(out, func(a, b Disk) int { return strings.Compare(a.ID, b.ID) })

	return out, nil
}
