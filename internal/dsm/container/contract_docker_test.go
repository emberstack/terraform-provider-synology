package container_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The image the contract pulls: one no other test uses, so pulling and
// deleting it cannot disturb another run.
const (
	dockerRepo = "busybox"
	dockerTag  = "1.36.1"
)

// dockerContract is how SYNO.Docker.Network, .Container, .Registry and .Image
// answer the calls the provider makes, on objects of its own: two networks
// in the documentation ranges, a project whose one container runs the
// pulled image, and a registry entry for a registry that does not exist.
func dockerContract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	prefix := dsmtest.Prefix + token
	netA, netB := prefix+"-na", prefix+"-nb"
	ref := dockerRepo + ":" + dockerTag

	// Image pull: a task, polled until finished; then list and get show it.
	if _, found, err := container.FindImage(ctx, c, dockerRepo, dockerTag); err != nil || found {
		t.Fatalf("before the pull, find image %s = %v, %v; want it absent", ref, found, err)
	}

	pull(t, c, dockerRepo, dockerTag)

	img, found, err := container.FindImage(ctx, c, dockerRepo, dockerTag)
	if err != nil || !found || img.Size == nil || img.Created == nil {
		t.Fatalf("after the pull, find image = %+v, %v, %v", img, found, err)
	}

	if d, err := container.GetImage(ctx, c, ref); err != nil || d.ID != img.ID || d.Digest == nil || !strings.HasPrefix(*d.Digest, "sha256:") {
		t.Errorf("get image by reference = %+v, %v; want its id and digest", d, err)
	}

	if _, err := container.GetImage(ctx, c, dockerRepo+":tfacc-none"); client.ErrorCode(err) != container.CodeImageUnknown {
		t.Errorf("get of a missing image answered %v, want code %d", err, container.CodeImageUnknown)
	}

	// A pull of a tag that does not exist.
	failedPull(t, c, dockerRepo, "tfacc-missing")

	// Networks: one with a subnet in a documentation range, then refusals.
	if err := container.CreateNetwork(ctx, c, container.NetworkSpec{Name: netA, Subnet: "198.51.100.0/24", IPRange: "198.51.100.128/25", Gateway: "198.51.100.1"}); err != nil {
		t.Fatalf("create network: %v", err)
	}

	a, found, err := container.FindNetwork(ctx, c, netA)
	if err != nil || !found || a.ID == "" || a.Driver != "bridge" || a.Subnet != "198.51.100.0/24" || a.IPRange != "198.51.100.128/25" ||
		a.Gateway != "198.51.100.1" || a.IPv6 || a.IPv6Subnet != nil || len(a.Containers) != 0 {
		t.Errorf("find network = %+v, %v, %v", a, found, err)
	}

	if err := container.CreateNetwork(ctx, c, container.NetworkSpec{Name: netA, Subnet: "203.0.113.0/24", Gateway: "203.0.113.1"}); client.ErrorCode(err) != container.CodeNetworkExists {
		t.Errorf("create of a taken name answered %v, want code %d", err, container.CodeNetworkExists)
	}

	if err := container.CreateNetwork(ctx, c, container.NetworkSpec{Name: netB, Subnet: "198.51.100.0/25", Gateway: "198.51.100.1"}); client.ErrorCode(err) != container.CodeNetworkOverlap {
		t.Errorf("create of an overlapping subnet answered %v, want code %d", err, container.CodeNetworkOverlap)
	}

	// A network with IPv6 lists its IPv6 subnet and gateway.
	if err := container.CreateNetwork(ctx, c, container.NetworkSpec{Name: netB, Subnet: "203.0.113.0/24", Gateway: "203.0.113.1", IPv6: true}); client.ErrorCode(err) != container.CodeNetworkCreateFailed {
		t.Errorf("create with IPv6 and no IPv6 subnet answered %v, want code %d", err, container.CodeNetworkCreateFailed)
	}

	spec := container.NetworkSpec{Name: netB, Subnet: "203.0.113.0/24", Gateway: "203.0.113.1", IPv6: true, IPv6Subnet: "2001:db8:1::/64", IPv6Gateway: "2001:db8:1::1"}
	if err := container.CreateNetwork(ctx, c, spec); err != nil {
		t.Fatalf("create IPv6 network: %v", err)
	}

	if b, found, err := container.FindNetwork(ctx, c, netB); err != nil || !found || !b.IPv6 || dsmtest.Str(b.IPv6Subnet) != "2001:db8:1::/64" ||
		dsmtest.Str(b.IPv6Gateway) != "2001:db8:1::1" || dsmtest.Str(b.IPv6IPRange) != "" || b.IPRange != "" {
		t.Errorf("find IPv6 network = %+v, %v, %v", b, found, err)
	}

	// A project whose container runs the pulled image.
	shareName := prefix + "-cx"
	if err := share.Create(ctx, c, shareName, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	if err := filestation.CreateFolder(ctx, c, "/"+shareName+"/app", false); err != nil {
		t.Fatalf("create folder: %v", err)
	}

	projectName := prefix + "-px"
	app := projectName + "-app-1"

	p, err := container.Create(ctx, c, projectName, "/"+shareName+"/app",
		"services:\n  app:\n    image: "+ref+"\n    command: [\"sleep\", \"infinity\"]\n")
	if err != nil {
		t.Fatalf("create project: %v", err)
	}

	if _, err := container.Build(ctx, c, p.ID); err != nil {
		t.Fatalf("build project: %v", err)
	}

	first := runningIs(t, c, app, true, "")
	if first.Image != ref || first.Project != projectName || first.IsPackage || first.ID == "" {
		t.Errorf("container = %+v; want image %s of project %s", first, ref, projectName)
	}

	// Start, stop, restart and kill, also in the state they already have.
	if err := container.StopContainer(ctx, c, app); err != nil {
		t.Errorf("stop: %v", err)
	}

	runningIs(t, c, app, false, "")

	if err := container.StopContainer(ctx, c, app); err != nil {
		t.Errorf("stop of a stopped container: %v", err)
	}

	if err := container.StartContainer(ctx, c, app); err != nil {
		t.Errorf("start: %v", err)
	}

	started := runningIs(t, c, app, true, first.StartedAt)

	if err := container.StartContainer(ctx, c, app); err != nil {
		t.Errorf("start of a running container: %v", err)
	}

	if err := container.RestartContainer(ctx, c, app); err != nil {
		t.Errorf("restart: %v", err)
	}

	restarted := runningIs(t, c, app, true, started.StartedAt)

	if err := container.KillContainer(ctx, c, app); err != nil {
		t.Errorf("kill: %v", err)
	}

	runningIs(t, c, app, false, "")

	if err := container.RestartContainer(ctx, c, app); err != nil {
		t.Errorf("restart of a stopped container: %v", err)
	}

	runningIs(t, c, app, true, restarted.StartedAt)

	for _, op := range []func(context.Context, *client.Client, string) error{container.StartContainer, container.StopContainer, container.RestartContainer} {
		err := op(ctx, c, prefix+"-none")
		if client.ErrorCode(err) != container.CodeGone {
			t.Errorf("an operation on a missing container answered %v, want code %d", err, container.CodeGone)
		}

		if !client.OutcomeUnknown(err) {
			t.Errorf("the client takes the answer for a missing container, %v, as a refusal; the provider relies on reading the list instead", err)
		}
	}

	// Membership: set connects and disconnects to match the list.
	if err := container.SetNetworkContainers(ctx, c, netA, []string{app}); err != nil {
		t.Errorf("set network containers: %v", err)
	}

	membersAre(t, c, netA, app)

	if err := container.SetNetworkContainers(ctx, c, netA, []string{prefix + "-none"}); err == nil {
		t.Errorf("set with a missing container succeeded")
	} else {
		t.Logf("set with a missing container answered %v", err)
	}

	membersAre(t, c, netA)

	if err := container.SetNetworkContainers(ctx, c, netA, []string{app}); err != nil {
		t.Errorf("set network containers: %v", err)
	}

	// Docker refuses to remove a network a container is connected to.
	var removeErr *container.RemoveError
	if err := container.RemoveNetwork(ctx, c, netA); !errors.As(err, &removeErr) || removeErr.NotFound() {
		t.Errorf("remove of a network in use answered %v; want a refusal", err)
	} else {
		t.Logf("remove of a network in use answered %v", err)
	}

	if err := container.SetNetworkContainers(ctx, c, netA, nil); err != nil {
		t.Errorf("set network containers to none: %v", err)
	}

	membersAre(t, c, netA)

	// Registry entries, while the container runs: trusting a self-signed
	// certificate must not restart Docker, which would restart it.
	running, _, err := container.FindContainer(ctx, c, app)
	if err != nil || !running.Running {
		t.Fatalf("container before the registry changes = %+v, %v", running, err)
	}

	registryContract(t, c, prefix)

	if after, _, err := container.FindContainer(ctx, c, app); err != nil || !after.Running || after.StartedAt != running.StartedAt {
		t.Errorf("after the registry changes, the container = %+v, %v; want it running since %s", after, err, running.StartedAt)
	}

	// Docker refuses to delete an image a container uses.
	if err := container.DeleteImage(ctx, c, dockerRepo, dockerTag); client.ErrorCode(err) != container.CodeImageDeleteFailed {
		t.Errorf("delete of an image in use answered %v, want code %d", err, container.CodeImageDeleteFailed)
	}

	if err := container.Delete(ctx, c, p.ID); err != nil {
		t.Errorf("delete project: %v", err)
	}

	waitFor(t, "the project's container to go", func() (bool, error) {
		_, found, err := container.FindContainer(ctx, c, app)
		return !found, err
	})

	for _, name := range []string{netA, netB} {
		if err := container.RemoveNetwork(ctx, c, name); err != nil {
			t.Errorf("remove network %s: %v", name, err)
		}
	}

	if _, found, err := container.FindNetwork(ctx, c, netA); err != nil || found {
		t.Errorf("after remove, find network = %v, %v", found, err)
	}

	if err := container.RemoveNetwork(ctx, c, netA); !errors.As(err, &removeErr) || !removeErr.NotFound() {
		t.Errorf("remove of a missing network answered %v; want not found", err)
	}

	// Deleting the project also deleted the image its container used.
	waitFor(t, "the project's image to go", func() (bool, error) {
		_, found, err := container.FindImage(ctx, c, dockerRepo, dockerTag)
		return !found, err
	})

	if err := container.DeleteImage(ctx, c, dockerRepo, dockerTag); client.ErrorCode(err) != container.CodeImageDeleteFailed {
		t.Errorf("delete of a missing image answered %v, want code %d", err, container.CodeImageDeleteFailed)
	}

	// An image no container used: delete removes it.
	pull(t, c, dockerRepo, dockerTag)

	if err := container.DeleteImage(ctx, c, dockerRepo, dockerTag); err != nil {
		t.Errorf("delete image: %v", err)
	}

	if _, found, err := container.FindImage(ctx, c, dockerRepo, dockerTag); err != nil || found {
		t.Errorf("after delete, find image = %v, %v", found, err)
	}

	if err := share.Delete(ctx, c, shareName); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

// registryContract creates, changes and deletes a registry entry for a
// registry that does not exist: DSM never contacts it.
func registryContract(t *testing.T, c *client.Client, prefix string) {
	t.Helper()

	ctx := context.Background()
	name := prefix + "-reg"

	before, err := container.Registries(ctx, c)
	if err != nil || before.Using == "" {
		t.Fatalf("registries = %+v, %v", before, err)
	}

	if hub, found := before.Find("Docker Hub"); !found || !hub.Builtin || hub.Username != nil {
		t.Errorf("Docker Hub entry = %+v, %v; want the built-in entry, without a username", hub, found)
	}

	spec := container.RegistrySpec{Name: name, URL: "https://registry.example.com", Username: "tfacc-user"}
	if err := container.CreateRegistry(ctx, c, spec, client.NewSecret("tfacc-registry-password")); err != nil {
		t.Fatalf("create registry: %v", err)
	}

	registryIs(t, c, spec)

	if err := container.CreateRegistry(ctx, c, spec, client.Secret{}); client.ErrorCode(err) != container.CodeRegistryFailed {
		t.Errorf("create of a taken name answered %v, want code %d", err, container.CodeRegistryFailed)
	}

	spec = container.RegistrySpec{Name: name, URL: "https://registry2.example.com", Username: "", TrustSelfSigned: true}
	if err := container.SetRegistry(ctx, c, spec, client.Secret{}); err != nil {
		t.Errorf("set registry: %v", err)
	}

	registryIs(t, c, spec)

	if err := container.SetRegistry(ctx, c, spec, client.NewSecret("tfacc-registry-password-2")); err != nil {
		t.Errorf("set registry with a password: %v", err)
	}

	if err := container.DeleteRegistry(ctx, c, name); err != nil {
		t.Errorf("delete registry: %v", err)
	}

	after, err := container.Registries(ctx, c)
	if _, found := after.Find(name); err != nil || found || after.Using != before.Using {
		t.Errorf("after delete, registries = %+v, %v", after, err)
	}

	// Deleting an entry that does not exist succeeds.
	if err := container.DeleteRegistry(ctx, c, name); err != nil {
		t.Errorf("delete of a missing registry: %v", err)
	}
}

func registryIs(t *testing.T, c *client.Client, want container.RegistrySpec) {
	t.Helper()

	list, err := container.Registries(context.Background(), c)
	r, found := list.Find(want.Name)

	if err != nil || !found || r.URL != want.URL || dsmtest.Str(r.Username) != want.Username || r.TrustSelfSigned != want.TrustSelfSigned || r.Builtin {
		t.Errorf("registry = %+v (username %s), %v, %v; want %+v", r, dsmtest.Str(r.Username), found, err, want)
	}
}

// pull pulls repository:tag and waits for the task to finish.
func pull(t *testing.T, c *client.Client, repository, tag string) {
	t.Helper()

	ctx := context.Background()

	task, err := container.PullStart(ctx, c, repository, tag)
	if err != nil {
		t.Fatalf("pull_start: %v", err)
	}

	// The task is listed from the start, under the id pull_start answered.
	if listed, err := container.PullListed(ctx, c, task); err != nil || !listed {
		t.Errorf("pull task listed right after pull_start = %v, %v; want listed", listed, err)
	}

	waitFor(t, "the pull of "+repository+":"+tag, func() (bool, error) {
		p, err := container.PullStatus(ctx, c, task)
		return p.Ended(), err
	})

	// Once its end is reported, the task is gone: pull_status answers 117.
	// (The task list then no longer holds it. It is not read here: the
	// pinned recording of the list holds tasks, since the test DSM keeps
	// tasks whose end nobody read, and the fake's reply without any,
	// {admin: null} as DSM answers at rest, would fail the shape check.)
	if p, err := container.PullStatus(ctx, c, task); err != nil || !p.Gone {
		t.Errorf("pull_status after the end = %+v, %v; want the task gone", p, err)
	}

	waitFor(t, "the image to be listed", func() (bool, error) {
		_, found, err := container.FindImage(ctx, c, repository, tag)
		return found, err
	})
}

// failedPull starts a pull of a tag that does not exist and logs how DSM
// reports it.
func failedPull(t *testing.T, c *client.Client, repository, tag string) {
	t.Helper()

	ctx := context.Background()

	task, err := container.PullStart(ctx, c, repository, tag)
	if err != nil {
		t.Logf("pull_start of a missing tag answered %v", err)
		return
	}

	var last container.Pull

	waitFor(t, "the failed pull to end", func() (bool, error) {
		p, err := container.PullStatus(ctx, c, task)
		last = p

		return p.Ended(), err
	})

	if !last.Failed {
		t.Errorf("a failed pull ended %+v; want it reported failed", last)
	}

	if _, found, err := container.FindImage(ctx, c, repository, tag); err != nil || found {
		t.Errorf("after a failed pull, find image = %v, %v", found, err)
	}
}

// runningIs waits until the container is running or stopped, and, when
// after is set, started after it; it returns the container.
func runningIs(t *testing.T, c *client.Client, name string, running bool, after string) container.Container {
	t.Helper()

	var last container.Container

	waitFor(t, "container "+name+" to be in the expected state", func() (bool, error) {
		x, found, err := container.FindContainer(context.Background(), c, name)
		last = x

		return found && x.Running == running && (after == "" || laterThan(x.StartedAt, after)), err
	})

	if last.Running != running {
		t.Errorf("container %s: running = %v (status %s, started %s), want %v", name, last.Running, last.Status, last.StartedAt, running)
	}

	return last
}

func laterThan(a, b string) bool {
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)

	return errA == nil && errB == nil && ta.After(tb)
}

func membersAre(t *testing.T, c *client.Client, network string, want ...string) {
	t.Helper()

	var last container.Network

	waitFor(t, "network "+network+"'s members", func() (bool, error) {
		n, _, err := container.FindNetwork(context.Background(), c, network)
		last = n

		return slices.Equal(n.Containers, want) || (len(want) == 0 && len(n.Containers) == 0), err
	})

	if !slices.Equal(last.Containers, want) && (len(want) != 0 || len(last.Containers) != 0) {
		t.Errorf("network %s has containers %v, want %v", network, last.Containers, want)
	}
}

// waitFor polls check for up to two minutes, and fails the test when it
// never reports done.
func waitFor(t *testing.T, what string, check func() (bool, error)) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Minute)

	for {
		done, err := check()
		if err != nil {
			t.Errorf("waiting for %s: %v", what, err)
			return
		}

		if done {
			return
		}

		if time.Now().After(deadline) {
			t.Errorf("gave up waiting for %s", what)
			return
		}

		time.Sleep(time.Second)
	}
}

func TestContainerDockerContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	dir := t.TempDir()

	c, err := client.New(client.Config{
		Endpoint:           f.URL(),
		Username:           f.Username,
		Password:           client.NewSecret(f.Password),
		InsecureSkipVerify: true,
		ShapeDir:           dir,
		WritePrefix:        dsmtest.Prefix,
		WriteAllow:         map[string][]string{"image": {dockerRepo}},
	})
	if err != nil {
		t.Fatal(err)
	}

	dockerContract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, dir, "SYNO.Docker.Network.", "SYNO.Docker.Container.", "SYNO.Docker.Registry.", "SYNO.Docker.Image.", "SYNO.Entry.Request.Polling.")
}

func TestAccContainerDockerContract(t *testing.T) {
	acctest.ImageCleanup(t, dockerRepo, dockerTag)
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.ContainerNetworks, acctest.ContainerRegistries, acctest.Shares)

	dockerContract(t, c, token, acctest.ShareVolume(t, c))
}
