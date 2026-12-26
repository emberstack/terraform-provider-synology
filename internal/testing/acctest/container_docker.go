package acctest

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// withoutContainerManager turns "Container Manager is not installed" into an
// empty list: a DSM without it has nothing to sweep.
func withoutContainerManager(names []string, err error) ([]string, error) {
	var unsupported *client.UnsupportedAPIError
	if errors.As(err, &unsupported) {
		return nil, nil
	}

	return names, err
}

// ContainerNetworks are Docker networks. Compose projects connect their
// containers to them, and Docker refuses to remove a network a container
// is connected to, so projects are swept first.
var ContainerNetworks = Kind{
	Name: "container network",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		return withoutContainerManager(dsmcontainer.NetworkNames(ctx, c))
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		n, found, err := dsmcontainer.FindNetwork(ctx, c, name)
		if err != nil || !found {
			return err
		}

		// Containers a test connected by hand are disconnected first, and
		// only test containers: one without the prefix, such as a
		// project's that uses the network, keeps the network.
		if len(n.Containers) > 0 {
			var others []string

			for _, m := range n.Containers {
				if !strings.HasPrefix(m, Prefix) {
					others = append(others, m)
				}
			}

			if len(others) > 0 {
				return kit.Problemf("containers without the prefix are connected to network %s: %s", name, strings.Join(others, ", "))
			}

			if err := dsmcontainer.SetNetworkContainers(ctx, c, name, nil); err != nil {
				return err
			}
		}

		return dsmcontainer.RemoveNetwork(ctx, c, name)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmcontainer.FindNetwork(ctx, c, name)
		return found, err
	},
	Before: []Kind{ContainerProjects},
}

// ContainerRegistries are Container Manager's registry entries.
var ContainerRegistries = Kind{
	Name: "container registry",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		return withoutContainerManager(dsmcontainer.RegistryNames(ctx, c))
	},
	Delete: dsmcontainer.DeleteRegistry,
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		list, err := dsmcontainer.Registries(ctx, c)
		if err != nil {
			return false, err
		}

		_, found := list.Find(name)

		return found, nil
	},
}

// writeAllowed reports whether SYNOLOGY_ACC_WRITE_ALLOW lists name in class, as
// the client's write guard reads it.
func writeAllowed(class, name string) (bool, error) {
	cfg, err := provider.ClientConfigFromEnv(os.LookupEnv, "acctest")
	if err != nil {
		return false, err
	}

	return slices.Contains(cfg.WriteAllow[class], name), nil
}

// AllowedImage returns repository when SYNOLOGY_ACC_WRITE_ALLOW lists it in
// its image class, and skips the test otherwise: images are named by their
// publisher, never with the prefix, so tests pull only those the operator
// allowed.
func AllowedImage(t *testing.T, repository string) string {
	t.Helper()

	allowed, err := writeAllowed("image", repository)
	if err != nil {
		t.Fatal(err)
	}

	if !allowed {
		t.Skipf("%s does not allow image=%s; tests pull and delete only images it lists", provider.EnvAccWriteAllow, repository)
	}

	return repository
}

// ImageCleanup makes sure repository:tag is absent before the test, and
// deletes it after the test whatever the outcome. The image must be one no
// other test uses: an allow-listed one. Call it before Setup, so its cleanup
// runs after Setup's sweeps have removed the projects whose containers may
// use the image.
func ImageCleanup(t *testing.T, repository, tag string) {
	t.Helper()
	PreCheckWrite(t)
	AllowedImage(t, repository)

	c := Client(t)

	remove := func() error {
		ctx := context.Background()

		_, found, err := dsmcontainer.FindImage(ctx, c, repository, tag)
		if err != nil || !found {
			return err
		}

		containers, err := dsmcontainer.Containers(ctx, c)
		if err != nil {
			return err
		}

		if i := slices.IndexFunc(containers, func(x dsmcontainer.Container) bool { return x.Image == repository+":"+tag }); i >= 0 {
			return kit.Problemf("container %s uses image %s:%s", containers[i].Name, repository, tag)
		}

		writeErr := dsmcontainer.DeleteImage(ctx, c, repository, tag)

		gone, err := kit.Converge(ctx, 15*time.Second, func(ctx context.Context) (bool, error) {
			_, found, err := dsmcontainer.FindImage(ctx, c, repository, tag)
			return !found, err
		})
		if err != nil {
			return err
		}

		if !gone {
			if writeErr != nil {
				return writeErr
			}

			return kit.Problemf("image %s:%s is still there", repository, tag)
		}

		return nil
	}

	if err := remove(); err != nil {
		t.Fatalf("removing image %s:%s before the test: %v", repository, tag, err)
	}

	t.Cleanup(func() {
		if err := remove(); err != nil {
			t.Errorf("removing image %s:%s after the test: %v", repository, tag, err)
		}
	})
}
