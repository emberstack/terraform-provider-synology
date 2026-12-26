package filestation

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Mount is one mount DSM lists. Its paths are volume paths, such as
// /volume1/share/mnt, not NAS paths.
type Mount struct {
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

// mountList is Mount.List's reply. A list DSM left out is nil.
type mountList struct {
	Config struct {
		ISO *bool `json:"enable_iso_mount"`
	} `json:"mountConfig"`
	ISO    *[]dsm.Object `json:"isoList"`
	Remote *[]dsm.Object `json:"remoteList"`
}

// ListMounts returns every ISO and remote mount. Both lists must be there, and
// every entry must name its mount point: a caller decides from them that
// nothing is mounted in a folder.
func ListMounts(ctx context.Context, c *client.Client) (Mounts, error) {
	return readMounts(ctx, c, true)
}

// ListISOMounts is ListMounts without the remote mounts, which it leaves
// empty: a remote entry the provider cannot read does not stop a caller that
// only asks about images.
func ListISOMounts(ctx context.Context, c *client.Client) (Mounts, error) {
	return readMounts(ctx, c, false)
}

func readMounts(ctx context.Context, c *client.Client, remote bool) (Mounts, error) {
	var data mountList
	if err := c.Call(ctx, MethodMountList, nil, &data); err != nil {
		return Mounts{}, err
	}

	mounts := Mounts{ISOEnabled: data.Config.ISO}

	var err error
	if mounts.ISO, err = decodeMounts(data.ISO, "isoList"); err != nil {
		return Mounts{}, err
	}

	if remote {
		if mounts.Remote, err = decodeMounts(data.Remote, "remoteList"); err != nil {
			return Mounts{}, err
		}
	}

	return mounts, nil
}

// decodeMounts reads one list of Mount.List's reply, called name there.
func decodeMounts(items *[]dsm.Object, name string) ([]Mount, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodMountList.API, Method: MethodMountList.Name, What: what}
	}

	if items == nil {
		return nil, unexpected("the reply lacks its " + name)
	}

	out := make([]Mount, 0, len(*items))

	for _, o := range *items {
		point := o.String("mount_point")
		if o == nil || point == nil || *point == "" {
			return nil, unexpected("a mount in its " + name + " lacks its mount point")
		}

		m := Mount{MountPoint: *point, AutoMount: o.String("auto_mount")}
		if s := o.String("source"); s != nil {
			m.Source = *s
		}

		out = append(out, m)
	}

	return out, nil
}

// NASPath turns a volume path DSM lists, such as /volume1/share/a, into the
// NAS path /share/a, as DSM's own mount manager does, and reports whether that
// is a managed path. It holds only where the shared folder's directory on the
// volume has the shared folder's name: compare a known path by its real path
// instead.
func NASPath(volumePath string) (string, bool) {
	rest, ok := strings.CutPrefix(volumePath, "/volume")
	if !ok {
		return "", false
	}

	i := strings.Index(rest, "/")
	if i < 1 {
		return "", false
	}

	p := rest[i:]

	return p, CheckPath(p) == ""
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
