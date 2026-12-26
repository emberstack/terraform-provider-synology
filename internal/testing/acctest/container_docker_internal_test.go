package acctest

import (
	"context"
	"regexp"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The sweep disconnects only test containers from a test network: one
// without the prefix, such as a project's that uses the network, keeps the
// network, with the sweep naming it. The client has no write prefix, so the
// write guard, which refuses such a set too, does not decide it.
func TestSweepContainerNetworkKeepsOtherContainers(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	f := dsmfake.New(t)
	f.AddDockerContainer(Prefix+"c1", "alpine:3.20", true, false)
	f.AddDockerContainer("app-1", "alpine:3.20", true, false)
	f.AddDockerNetwork(Prefix+"shared", "198.51.100.0/24", "198.51.100.1", Prefix+"c1", "app-1")
	f.AddDockerNetwork(Prefix+"own", "203.0.113.0/24", "203.0.113.1", Prefix+"c1")

	c, err := client.New(client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true, ShapeDir: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = c.Close(ctx) })

	err = ContainerNetworks.Delete(ctx, c, Prefix+"shared")
	if err == nil || !regexp.MustCompile(`without the prefix.*app-1`).MatchString(err.Error()) {
		t.Fatalf("sweeping a network with app-1 connected = %v; want a refusal naming app-1", err)
	}

	if n := f.Calls("SYNO.Docker.Network.set"); n != 0 {
		t.Fatalf("SYNO.Docker.Network.set sent %d times", n)
	}

	if n, ok := f.DockerNetwork(Prefix + "shared"); !ok || len(n.Members) != 2 {
		t.Fatalf("network %s = %+v, %v; want it kept with both members", Prefix+"shared", n, ok)
	}

	if err := ContainerNetworks.Delete(ctx, c, Prefix+"own"); err != nil {
		t.Fatal(err)
	}

	if _, ok := f.DockerNetwork(Prefix + "own"); ok {
		t.Fatalf("network %s with test containers only was not swept", Prefix+"own")
	}
}
