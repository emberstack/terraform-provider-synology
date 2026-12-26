package container_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestDockerWriteGuard sends, with the write guard on, every write the
// guard must refuse, and checks that none reached DSM.
func TestDockerWriteGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		WritePrefix:        dsmtest.Prefix,
		WriteAllow:         map[string][]string{"image": {"busybox"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(context.Background()) })

	ctx := context.Background()
	name := dsmtest.Prefix + "x"

	// A prefixed network with a member that lacks the prefix, such as a
	// project's container connected to it.
	f.AddDockerContainer("app-1", "alpine:3.20", true, false)
	f.AddDockerNetwork(dsmtest.Prefix+"shared", "198.51.100.0/24", "198.51.100.1", "app-1")

	for _, tc := range []struct {
		what   string
		method string
		send   func() error
	}{
		{"a network outside the documentation ranges", "SYNO.Docker.Network.create", func() error {
			return container.CreateNetwork(ctx, c, container.NetworkSpec{Name: name, Subnet: "172.17.0.0/24", Gateway: "172.17.0.1"})
		}},
		{"a network Docker would pick a subnet for", "SYNO.Docker.Network.create", func() error {
			return container.CreateNetwork(ctx, c, container.NetworkSpec{Name: name})
		}},
		{"an IPv6 subnet outside 2001:db8::/32", "SYNO.Docker.Network.create", func() error {
			return container.CreateNetwork(ctx, c, container.NetworkSpec{Name: name, Subnet: "198.51.100.0/24", Gateway: "198.51.100.1",
				IPv6: true, IPv6Subnet: "fd00::/64", IPv6Gateway: "fd00::1"})
		}},
		{"a network without the prefix", "SYNO.Docker.Network.create", func() error {
			return container.CreateNetwork(ctx, c, container.NetworkSpec{Name: "net", Subnet: "198.51.100.0/24", Gateway: "198.51.100.1"})
		}},
		{"a container without the prefix on a network", "SYNO.Docker.Network.set", func() error {
			return container.SetNetworkContainers(ctx, c, name, []string{"app-1"})
		}},
		{"disconnecting a container without the prefix by leaving it out", "SYNO.Docker.Network.set", func() error {
			return container.SetNetworkContainers(ctx, c, dsmtest.Prefix+"shared", nil)
		}},
		{"removing a network without the prefix", "SYNO.Docker.Network.remove", func() error {
			return container.RemoveNetwork(ctx, c, "bridge")
		}},
		{"starting a container without the prefix", "SYNO.Docker.Container.start", func() error {
			return container.StartContainer(ctx, c, "app-1")
		}},
		{"killing a container without the prefix", "SYNO.Docker.Container.signal", func() error {
			return container.KillContainer(ctx, c, "app-1")
		}},
		{"pulling an image not in the allow-list", "SYNO.Docker.Image.pull_start", func() error {
			_, err := container.PullStart(ctx, c, "alpine", "3.20")
			return err
		}},
		{"pulling a repository that only starts like an allowed one", "SYNO.Docker.Image.pull_start", func() error {
			_, err := container.PullStart(ctx, c, "busybox/evil", "1")
			return err
		}},
		{"deleting an image not in the allow-list", "SYNO.Docker.Image.delete", func() error {
			return container.DeleteImage(ctx, c, "alpine", "3.20")
		}},
		{"a registry without the prefix", "SYNO.Docker.Registry.create", func() error {
			return container.CreateRegistry(ctx, c, container.RegistrySpec{Name: "Docker Hub", URL: "https://registry.example.com"}, client.Secret{})
		}},
		{"rewriting a registry without the prefix", "SYNO.Docker.Registry.set", func() error {
			return container.SetRegistry(ctx, c, container.RegistrySpec{Name: "Docker Hub", URL: "https://registry.example.com"}, client.Secret{})
		}},
		{"deleting a registry without the prefix", "SYNO.Docker.Registry.delete", func() error {
			return container.DeleteRegistry(ctx, c, "Docker Hub")
		}},
	} {
		err := tc.send()

		var refused *client.RequestError
		if !errors.As(err, &refused) || client.OutcomeUnknown(err) {
			t.Errorf("%s: %v; want a refusal before sending", tc.what, err)
		}

		if refused != nil && !strings.HasSuffix(refused.What, "while SYNOLOGY_ACC_WRITE_PREFIX, the acceptance tests' setting, is set") {
			t.Errorf("%s: %q does not name the setting that refuses it", tc.what, refused.What)
		}

		if n := f.Calls(tc.method); n != 0 {
			t.Errorf("%s: %s reached DSM %d times", tc.what, tc.method, n)
		}
	}

	if n, _ := f.DockerNetwork(dsmtest.Prefix + "shared"); len(n.Members) != 1 {
		t.Errorf("network %s members = %v; the guard let a set disconnect app-1", n.Name, n.Members)
	}
}

// A set that leaves out only prefixed members passes the guard: the members
// it disconnects are checked, not refused wholesale.
func TestDockerWriteGuardDisconnectsPrefixed(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer(dsmtest.Prefix+"c1", "alpine:3.20", true, false)
	f.AddDockerNetwork(dsmtest.Prefix+"net", "198.51.100.0/24", "198.51.100.1", dsmtest.Prefix+"c1")

	c, _ := dsmtest.FakeClient(t, f)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	if err := container.SetNetworkContainers(context.Background(), c, dsmtest.Prefix+"net", nil); err != nil {
		t.Fatal(err)
	}

	if n, _ := f.DockerNetwork(dsmtest.Prefix + "net"); len(n.Members) != 0 {
		t.Fatalf("network members = %v, want none", n.Members)
	}
}

// Only the write guard needs the members a set leaves out, so without a write
// prefix the network is not read before the set.
func TestSetNetworkContainersReadsOnlyForGuard(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerContainer("app-1", "alpine:3.20", true, false)
	f.AddDockerNetwork("shared", "198.51.100.0/24", "198.51.100.1", "app-1")

	c, err := client.New(client.Config{Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(context.Background()) })

	if err := container.SetNetworkContainers(context.Background(), c, "shared", nil); err != nil {
		t.Fatal(err)
	}

	if n := f.Calls("SYNO.Docker.Network.list"); n != 0 {
		t.Errorf("the set read the networks %d times", n)
	}

	if n, _ := f.DockerNetwork("shared"); len(n.Members) != 0 {
		t.Errorf("network members = %v, want none", n.Members)
	}
}
