package acctest

import (
	"context"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
)

// File Station objects that outlive what they point at: a sharing link stays,
// marked broken, after its shared folder is deleted, and an ISO mount is
// named by its mount point. Both are named here by their path without the
// leading slash, so that the sweep's prefix check applies to the shared
// folder; a link's id, which opens it, is never a name.

// SharingLinks are File Station sharing links, by the path they share.
var SharingLinks = Kind{
	Name: "sharing link",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		links, err := dsmfilestation.ListLinks(ctx, c)
		if err != nil {
			return nil, err
		}

		var names []string

		seen := map[string]bool{}

		for _, l := range links {
			if name := strings.TrimPrefix(l.Path, "/"); !seen[name] {
				seen[name] = true
				names = append(names, name)
			}
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		links, err := dsmfilestation.ListLinks(ctx, c)
		if err != nil {
			return err
		}

		for _, l := range links {
			if l.Path == "/"+name {
				if err := dsmfilestation.DeleteLink(ctx, c, l.ID); err != nil {
					return err
				}
			}
		}

		return nil
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		links, err := dsmfilestation.ListLinks(ctx, c)
		if err != nil {
			return false, err
		}

		for _, l := range links {
			if l.Path == "/"+name {
				return true, nil
			}
		}

		return false, nil
	},
}

// ISOMounts are File Station ISO mounts, by their mount point. A mount lives
// in a shared folder, so sweep it before Shares.
var ISOMounts = Kind{
	Name: "ISO mount",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		mounts, err := dsmfilestation.ListMounts(ctx, c)
		if err != nil {
			return nil, err
		}

		var names []string

		for _, m := range mounts.ISO {
			if p, ok := mountNASPath(m.MountPoint); ok {
				names = append(names, strings.TrimPrefix(p, "/"))
			}
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		return dsmfilestation.Unmount(ctx, c, "/"+name)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		mounts, err := dsmfilestation.ListMounts(ctx, c)
		if err != nil {
			return false, err
		}

		for _, m := range mounts.ISO {
			if p, ok := mountNASPath(m.MountPoint); ok && p == "/"+name {
				return true, nil
			}
		}

		return false, nil
	},
}

// mountNASPath turns DSM's /volumeN/share/... into /share/....
func mountNASPath(volumePath string) (string, bool) {
	rest, ok := strings.CutPrefix(volumePath, "/volume")
	if !ok {
		return "", false
	}

	i := strings.Index(rest, "/")
	if i < 1 {
		return "", false
	}

	return rest[i:], client.CheckNASPath(rest[i:]) == ""
}
