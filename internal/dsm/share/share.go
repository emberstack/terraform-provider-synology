package share

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Share is one shared folder. Fields DSM did not return are nil.
type Share struct {
	Name *string
	// Volume is the volume the shared folder lives on, such as /volume1.
	Volume              *string
	Description         *string
	UUID                *string
	Hidden              *bool
	RecycleBin          *bool
	RecycleBinAdminOnly *bool
	// HideUnreadable hides subfolders and files from users without
	// permission (additional advance_setting).
	HideUnreadable *bool
	// CopyOnWrite is btrfs data checksumming and copy-on-write
	// (enable_share_cow).
	CopyOnWrite *bool
	// Compression is btrfs file compression (enable_share_compress).
	Compression *bool
	// QuotaMB is the shared-folder quota in MB; 0 means none (quota_value).
	QuotaMB *int64
	// QuotaUsedMB is the space the shared folder uses, in MB
	// (share_quota_used).
	QuotaUsedMB *float64
	// QuotaStatus is v1, v2, updating or incompatible.
	QuotaStatus *string
	// Encryption is 0 for a shared folder that is not encrypted.
	Encryption *int64
	ACLMode    *bool
	// WormMode is normal, enterprise or compliance (data source reads only).
	WormMode *string
	Missing  *bool
	Offline  *bool
	// ColdStorage is set on a cold-storage shared folder (data source reads
	// only).
	ColdStorage *bool
	// Moving is set while DSM moves the shared folder to another volume.
	Moving *bool
	// Applying is set while DSM applies a setting as a background task, such
	// as a copy-on-write or compression change.
	Applying *bool
	// TaskID is the background task DSM runs on the shared folder, or empty.
	TaskID *string
}

// The additional keys the resource reads, and the ones only the data sources
// add: cold-storage and WORM attributes, and the include_* keys that list
// missing, offline, cold-storage and WORM shared folders too.
var (
	resourceKeys = []string{
		"hidden", "recyclebin", "advance_setting", "share_quota", "enable_share_cow", "enable_share_compress",
		"encryption", "is_aclmode", "is_missing_share", "is_offline_share", "is_share_moving",
	}
	reportKeys = []string{
		"is_cold_storage_share", "load_worm_attr",
		"include_missing_share", "include_offline_share", "include_cold_storage_share", "include_worm_share",
	}
)

// List returns every shared folder with the settings the resource manages.
func List(ctx context.Context, c *client.Client) ([]Share, error) {
	return list(ctx, c, resourceKeys)
}

// ListAll returns every shared folder with everything the data sources
// report, missing, offline, cold-storage and WORM ones included. A row may
// lack a UUID.
func ListAll(ctx context.Context, c *client.Client) ([]Share, error) {
	return list(ctx, c, append(append([]string(nil), resourceKeys...), reportKeys...))
}

func list(ctx context.Context, c *client.Client, additional []string) ([]Share, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodList, client.Params{
		"shareType":  "all",
		"additional": additional,
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodList, data, "shares")
	if err != nil {
		return nil, err
	}

	shares := make([]Share, 0, len(items))
	for _, item := range items {
		shares = append(shares, Share{
			Name:                item.String("name"),
			Volume:              item.String("vol_path"),
			Description:         item.String("desc"),
			UUID:                item.String("uuid"),
			Hidden:              item.Bool("hidden"),
			RecycleBin:          item.Bool("enable_recycle_bin"),
			RecycleBinAdminOnly: item.Bool("recycle_bin_admin_only"),
			HideUnreadable:      item.Bool("hide_unreadable"),
			CopyOnWrite:         item.Bool("enable_share_cow"),
			Compression:         item.Bool("enable_share_compress"),
			QuotaMB:             item.Int("quota_value"),
			QuotaUsedMB:         float(item, "share_quota_used"),
			QuotaStatus:         item.String("share_quota_status"),
			Encryption:          item.Int("encryption"),
			ACLMode:             item.Bool("is_aclmode"),
			WormMode:            item.String("worm_subvol_mode"),
			Missing:             item.Bool("is_missing_share"),
			Offline:             item.Bool("is_offline_share"),
			ColdStorage:         item.Bool("is_cold_storage_share"),
			Moving:              item.Bool("is_share_moving"),
			Applying:            item.Bool("is_applying_settings"),
			TaskID:              item.String("task_id"),
		})
	}

	return shares, nil
}

// float reads a number field leniently, as dsm.Object reads the others.
func float(o dsm.Object, key string) *float64 {
	raw, ok := o[key]
	if !ok || string(raw) == "null" {
		return nil
	}

	var f float64
	if json.Unmarshal(raw, &f) != nil {
		return nil
	}

	return &f
}

// Busy reports whether DSM is still applying a change to the shared folder:
// a background task, a move, or a quota DSM recalculates.
func (s Share) Busy() bool {
	return (s.Applying != nil && *s.Applying) || (s.Moving != nil && *s.Moving) ||
		(s.QuotaStatus != nil && *s.QuotaStatus == "updating")
}

// Find returns the shared folder named exactly name, or found=false when the
// complete list does not contain it.
func Find(ctx context.Context, c *client.Client, name string) (Share, bool, error) {
	shares, err := List(ctx, c)
	if err != nil {
		return Share{}, false, err
	}

	for _, s := range shares {
		if s.Name != nil && *s.Name == name {
			if s.UUID == nil {
				return Share{}, false, &client.UnexpectedReplyError{API: MethodList.API, Method: MethodList.Name, What: "DSM lists the shared folder without a uuid"}
			}

			return s, true, nil
		}
	}

	return Share{}, false, nil
}

// Names returns every shared folder name.
func Names(ctx context.Context, c *client.Client) ([]string, error) {
	shares, err := List(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(shares))
	for _, s := range shares {
		if s.Name != nil {
			names = append(names, *s.Name)
		}
	}

	return names, nil
}
