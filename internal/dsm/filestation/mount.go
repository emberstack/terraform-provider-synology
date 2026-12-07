package filestation

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Mount is one mount DSM lists. Its paths are volume paths, such as
// /volume1/share/mnt, not NAS paths.
type Mount struct {
	// Kind is "iso" for an image, otherwise the remote protocol.
	Kind       string
	Source     string
	MountPoint string
	// AutoMount is "yes", "no" or "fail" as DSM reports it, or nil.
	AutoMount *string
}

// Failed reports a mount DSM lists with auto_mount "fail": its mount at boot
// failed, so nothing is mounted, and DSM's File Station shows it as an error.
func (m Mount) Failed() bool {
	return m.AutoMount != nil && *m.AutoMount == "fail"
}

// Mounts is what Mount.List.get reports.
type Mounts struct {
	ISOEnabled *bool
	ISO        []Mount
	Remote     []Mount
}

// All returns every mount, ISO and remote.
func (m Mounts) All() []Mount {
	return append(append([]Mount(nil), m.ISO...), m.Remote...)
}

// FindISO returns the ISO mount whose mount point is the volume path
// realPath.
func (m Mounts) FindISO(realPath string) (Mount, bool) {
	for _, iso := range m.ISO {
		if iso.MountPoint == realPath {
			return iso, true
		}
	}

	return Mount{}, false
}

// ListMounts returns every ISO and remote mount. Both lists must be there:
// absence is decided from them.
func ListMounts(ctx context.Context, c *client.Client) (Mounts, error) {
	var data struct {
		Config struct {
			ISO *bool `json:"enable_iso_mount"`
		} `json:"mountConfig"`
		ISO    *[]dsm.Object `json:"isoList"`
		Remote *[]dsm.Object `json:"remoteList"`
	}

	if err := c.Call(ctx, MethodMountList, nil, &data); err != nil {
		return Mounts{}, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodMountList.API, Method: MethodMountList.Name, What: what}
	}

	if data.ISO == nil || data.Remote == nil {
		return Mounts{}, unexpected("the reply lacks its isoList or remoteList")
	}

	decode := func(items []dsm.Object, kind string) ([]Mount, error) {
		out := make([]Mount, 0, len(items))

		for _, o := range items {
			point := o.String("mount_point")
			if o == nil || point == nil || *point == "" {
				return nil, unexpected("a mount lacks its mount point")
			}

			m := Mount{Kind: kind, MountPoint: *point, AutoMount: o.String("auto_mount")}
			if s := o.String("source"); s != nil {
				m.Source = *s
			}

			if t := o.String("type"); t != nil && kind != "iso" {
				m.Kind = *t
			}

			out = append(out, m)
		}

		return out, nil
	}

	iso, err := decode(*data.ISO, "iso")
	if err != nil {
		return Mounts{}, err
	}

	remote, err := decode(*data.Remote, "remote")
	if err != nil {
		return Mounts{}, err
	}

	return Mounts{ISOEnabled: data.Config.ISO, ISO: iso, Remote: remote}, nil
}

// MountISO mounts the image source (a NAS path) on the empty folder
// mountPoint. The provider manages the folder itself (user_set), so DSM
// neither creates nor deletes it. With auto, DSM mounts it again at boot.
func MountISO(ctx context.Context, c *client.Client, source, mountPoint string, auto bool) error {
	return c.Call(ctx, MethodMountISO, client.Params{"source": source, "mount_point": mountPoint, "auto_mount": auto, "user_set": true}, nil)
}

// Unmount unmounts the ISO image mounted on the folder mountPoint (a NAS
// path), and leaves the folder.
func Unmount(ctx context.Context, c *client.Client, mountPoint string) error {
	var data json.RawMessage
	return c.Call(ctx, MethodUnmount, client.Params{"mount_type": "iso", "is_mount_point": true, "mount_point": mountPoint}, &data)
}
