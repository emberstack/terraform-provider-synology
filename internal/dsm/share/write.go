package share

import (
	"context"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// MaxDescription is the longest description DSM accepts, in characters; a
// longer one is refused with CodeRefused.
const MaxDescription = 64

// busyWaits are the pauses before each repeat of a write DSM answered with
// CodeBusy.
var busyWaits = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}

// Settings are the shared-folder fields the provider manages. Every create
// and set carries the first five. The pointer fields are sent only when set:
// a set keeps what it leaves out.
type Settings struct {
	Volume              string
	Description         string
	Hidden              bool
	RecycleBin          bool
	RecycleBinAdminOnly bool
	// HideUnreadable hides subfolders and files from users without
	// permission.
	HideUnreadable *bool
	// CopyOnWrite, Compression and QuotaMB need a btrfs volume. A set that
	// changes one of the first two runs as a background task (the reply carries
	// a task_id).
	CopyOnWrite *bool
	// Compression needs CopyOnWrite.
	Compression *bool
	// QuotaMB is the quota in MB; 0 removes it.
	QuotaMB *int64
}

// shareInfo builds the shareinfo object. Its name comes from the same variable
// as the request's name parameter, which the write guard checks.
func shareInfo(name string, s Settings) map[string]any {
	info := map[string]any{
		"name":                   name,
		"vol_path":               s.Volume,
		"desc":                   s.Description,
		"hidden":                 s.Hidden,
		"enable_recycle_bin":     s.RecycleBin,
		"recycle_bin_admin_only": s.RecycleBinAdminOnly,
	}

	if s.HideUnreadable != nil {
		info["hide_unreadable"] = *s.HideUnreadable
	}

	if s.CopyOnWrite != nil {
		info["enable_share_cow"] = *s.CopyOnWrite
	}

	if s.Compression != nil {
		info["enable_share_compress"] = *s.Compression
	}

	if s.QuotaMB != nil {
		info["share_quota"] = *s.QuotaMB
	}

	return info
}

// Matches reports whether DSM's shared folder carries exactly these settings.
// Settings left nil are not compared. A btrfs setting DSM does not report, as it
// may not on another file system, counts as off.
func (s Settings) Matches(sh Share) bool {
	return sh.Volume != nil && *sh.Volume == s.Volume &&
		sh.Description != nil && *sh.Description == s.Description &&
		sh.Hidden != nil && *sh.Hidden == s.Hidden &&
		sh.RecycleBin != nil && *sh.RecycleBin == s.RecycleBin &&
		sh.RecycleBinAdminOnly != nil && *sh.RecycleBinAdminOnly == s.RecycleBinAdminOnly &&
		(s.HideUnreadable == nil || (sh.HideUnreadable != nil && *sh.HideUnreadable == *s.HideUnreadable)) &&
		sameOrOff(s.CopyOnWrite, sh.CopyOnWrite) &&
		sameOrOff(s.Compression, sh.Compression) &&
		sameOrOff(s.QuotaMB, sh.QuotaMB)
}

// Settled reports whether DSM shows these settings and has finished applying
// them: no background task, move or quota recalculation runs on the folder.
func (s Settings) Settled(sh Share) bool {
	return s.Matches(sh) && !sh.Busy()
}

// sameOrOff compares a wanted btrfs setting with DSM's: false or 0 where DSM
// reports none.
func sameOrOff[T comparable](want, have *T) bool {
	var off T
	if have == nil {
		have = &off
	}

	return want == nil || *want == *have
}

// lockShares serialises shared-folder writes per client: DSM refuses
// overlapping shared-folder operations, and one provider process shares one
// client across resources. Permission writes take their own, narrower lock
// (LockPermissionsAcross), because SYNO.Core.Share.Permission is a separate API.
func lockShares(c *client.Client) func() {
	return dsm.Serialize(c, api)
}

// Create creates a shared folder.
func Create(ctx context.Context, c *client.Client, name string, s Settings) error {
	defer lockShares(c)()

	return retryBusy(ctx,
		func() error {
			return c.Call(ctx, MethodCreate, client.Params{"name": name, "shareinfo": shareInfo(name, s)}, nil)
		},
		func(ctx context.Context) (bool, error) {
			_, found, err := Find(ctx, c, name)
			return found, err
		})
}

// Set writes the managed settings of a shared folder. Callers leave out the
// settings DSM already shows: sending CopyOnWrite or Compression starts a
// background task.
func Set(ctx context.Context, c *client.Client, name string, s Settings) error {
	defer lockShares(c)()

	return retryBusy(ctx,
		func() error {
			return c.Call(ctx, MethodSet, client.Params{"name": name, "shareinfo": shareInfo(name, s)}, nil)
		},
		func(ctx context.Context) (bool, error) {
			sh, found, err := Find(ctx, c, name)
			return found && s.Matches(sh), err
		})
}

// Delete deletes a shared folder and everything in it.
func Delete(ctx context.Context, c *client.Client, name string) error {
	defer lockShares(c)()

	return retryBusy(ctx,
		func() error {
			return c.Call(ctx, MethodDelete, client.Params{"name": []string{name}}, nil)
		},
		func(ctx context.Context) (bool, error) {
			_, found, err := Find(ctx, c, name)
			return !found, err
		})
}

// retryBusy sends a write, and sends it again only when DSM answered CodeBusy
// and a read shows the write had no effect. If the read shows the effect, or
// fails, the busy error is returned for the caller to reconcile by reading.
func retryBusy(ctx context.Context, write func() error, effective func(context.Context) (bool, error)) error {
	for attempt := 0; ; attempt++ {
		err := write()
		if client.ErrorCode(err) != CodeBusy || attempt >= len(busyWaits) {
			return err
		}

		done, readErr := effective(ctx)
		if readErr != nil || done {
			return err
		}

		select {
		case <-ctx.Done():
			return err
		case <-time.After(busyWaits[attempt]):
		}
	}
}
