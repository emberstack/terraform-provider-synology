package container_test

import (
	"context"
	"fmt"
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

const (
	sleeper = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n"
	shorter = "services:\n  app:\n    image: alpine:3.20\n    command: [\"sleep\", \"86400\"]\n"
	// broken pulls from a registry that cannot exist.
	broken = "services:\n  app:\n    image: registry.invalid/alpine:3.20\n"
	// slow takes seconds to build: compose waits for the healthcheck of a,
	// which fails until its fourth second, before it starts b.
	slow = "services:\n  a:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n    healthcheck:\n" +
		"      test: [\"CMD\", \"sh\", \"-c\", \"test -f /tmp/ok || (sleep 4 && touch /tmp/ok && false)\"]\n      interval: 2s\n      retries: 10\n" +
		"  b:\n    image: alpine:3.20\n    command: [\"sleep\", \"infinity\"]\n    depends_on:\n      a:\n        condition: service_healthy\n"
)

// contract is how SYNO.Docker.Project answers the calls the provider makes,
// including the refusals it relies on, in folders of a shared folder of its
// own.
func contract(t *testing.T, c *client.Client, token, volume string) {
	t.Helper()

	ctx := context.Background()
	shareName := dsmtest.Prefix + token + "-cm"
	root := "/" + shareName
	nameA, nameB, nameC := dsmtest.Prefix+token+"-a", dsmtest.Prefix+token+"-b", dsmtest.Prefix+token+"-c"

	if err := share.Create(ctx, c, shareName, share.Settings{Volume: volume}); err != nil {
		t.Fatalf("create shared folder: %v", err)
	}

	for _, dir := range []string{"a", "b", "c", "order1", "order2", "order3"} {
		if err := filestation.CreateFolder(ctx, c, root+"/"+dir, false); err != nil {
			t.Fatalf("create folder: %v", err)
		}
	}

	// A folder without a compose file, or that does not exist, reads empty;
	// a shared folder that does not exist is an error.
	for _, p := range []string{root + "/a", root + "/missing"} {
		if f, err := container.ShareInfo(ctx, c, p); err != nil || f.HasCompose || f.ComposePath != "" {
			t.Errorf("get_share_info of %s = %+v, %v; want no compose file", p, f, err)
		}
	}

	if _, err := container.ShareInfo(ctx, c, root+"-missing/x"); client.ErrorCode(err) != container.CodeShareMissing {
		t.Errorf("get_share_info in a missing shared folder answered %v, want code %d", err, container.CodeShareMissing)
	}

	a, err := container.Create(ctx, c, nameA, root+"/a", sleeper)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if a.Name != nameA || dsmtest.Str(a.Content) != sleeper || dsmtest.Str(a.Status) != container.StatusCreated ||
		dsmtest.Str(a.SharePath) != root+"/a" || dsmtest.Str(a.RealPath) != volume+root+"/a" || dsmtest.True(a.IsPackage) {
		t.Errorf("create answered %+v", a)
	}

	for _, tc := range []struct {
		what, name, folder string
		code               int
	}{
		{"a taken name", nameA, root + "/b", container.CodeNameTaken},
		{"a folder another project uses", nameB, root + "/a", container.CodeFolderTaken},
		{"a missing folder", nameB, root + "/missing", container.CodeFolderMissing},
		{"a name with capitals", dsmtest.Prefix + token + "-Upper", root + "/c", container.CodeInvalidName},
	} {
		if _, err := container.Create(ctx, c, tc.name, tc.folder, sleeper); client.ErrorCode(err) != tc.code {
			t.Errorf("create with %s answered %v, want code %d", tc.what, err, tc.code)
		}
	}

	// create wrote compose.yaml, which File Station sees too.
	if f, err := container.ShareInfo(ctx, c, root+"/a"); err != nil || !f.HasCompose || f.ComposeName() != "compose.yaml" ||
		f.ComposePath != volume+root+"/a/compose.yaml" || f.Content != sleeper {
		t.Errorf("get_share_info after create = %+v, %v", f, err)
	}

	if got, err := filestation.Download(ctx, c, root+"/a/compose.yaml"); err != nil || string(got) != sleeper {
		t.Errorf("compose.yaml holds %q, %v", got, err)
	}

	if p, found, err := container.Find(ctx, c, nameA); err != nil || !found || p.ID != a.ID || p.Content != nil {
		t.Errorf("find = %+v, %v, %v; want the project without content", p, found, err)
	}

	if _, err := container.Log(ctx, c, a.ID); client.ErrorCode(err) != container.CodeNoLog {
		t.Errorf("log before any action answered %v, want code %d", err, container.CodeNoLog)
	}

	if err := container.Update(ctx, c, a.ID, shorter); err != nil {
		t.Fatalf("update: %v", err)
	}

	// A project that was never built reads as stopped once updated.
	if p, err := container.Get(ctx, c, a.ID); err != nil || dsmtest.Str(p.Content) != shorter || dsmtest.Str(p.Status) != container.StatusStopped || len(p.ContainerIDs) != 0 {
		t.Errorf("get after update = content %q, status %s, %v", dsmtest.Str(p.Content), dsmtest.Str(p.Status), err)
	}

	out, err := container.Build(ctx, c, a.ID)
	if code, ok := container.ExitCode(out); err != nil || !ok || code != 0 {
		t.Fatalf("build = exit %d (%v), %v", code, ok, err)
	}

	if log, err := container.Log(ctx, c, a.ID); err != nil || !strings.Contains(log, "Exit Code: 0") {
		t.Errorf("log after build = %v; want the build's output", err)
	}

	status := func(id, want string) {
		t.Helper()

		if p, err := container.Get(ctx, c, id); err != nil || dsmtest.Str(p.Status) != want {
			t.Errorf("status = %s, %v; want %s", dsmtest.Str(p.Status), err, want)
		}
	}

	status(a.ID, container.StatusRunning)

	if p, _, err := container.Find(ctx, c, nameA); err != nil || len(p.ContainerIDs) != 1 {
		t.Errorf("after build, list shows containers %v, %v; want one", p.ContainerIDs, err)
	}

	get := func(id string) container.Project {
		t.Helper()

		p, err := container.Get(ctx, c, id)
		if err != nil {
			t.Fatalf("get: %v", err)
		}

		return p
	}

	// A build that changes nothing still moves updated_at, which reads do
	// not.
	before := get(a.ID)
	if before.Running == nil || *before.Running != 1 {
		t.Errorf("get shows %v containers running, want 1", before.Running)
	}

	if dsmtest.Str(get(a.ID).UpdatedAt) != dsmtest.Str(before.UpdatedAt) {
		t.Errorf("a read moved updated_at")
	}

	if _, err := container.Build(ctx, c, a.ID); err != nil {
		t.Fatalf("build: %v", err)
	}

	if after := get(a.ID); dsmtest.Str(after.UpdatedAt) == dsmtest.Str(before.UpdatedAt) || strings.Join(after.ContainerIDs, ",") != strings.Join(before.ContainerIDs, ",") {
		t.Errorf("a build that changes nothing: updated_at %s -> %s, containers %v -> %v",
			dsmtest.Str(before.UpdatedAt), dsmtest.Str(after.UpdatedAt), before.ContainerIDs, after.ContainerIDs)
	}

	// Stop moves updated_at; start does not; neither changes log, which
	// keeps the build's output.
	buildLog, _ := container.Log(ctx, c, a.ID)
	beforeStop := get(a.ID)

	if out, err := container.Stop(ctx, c, a.ID); err != nil || !strings.Contains(out, "Exit Code: 0") {
		t.Errorf("stop: %v", err)
	}

	status(a.ID, container.StatusStopped)

	stopped := get(a.ID)
	if dsmtest.Str(stopped.UpdatedAt) == dsmtest.Str(beforeStop.UpdatedAt) {
		t.Errorf("stop left updated_at")
	}

	if _, err := container.Start(ctx, c, a.ID); err != nil {
		t.Errorf("start: %v", err)
	}

	status(a.ID, container.StatusRunning)

	if dsmtest.Str(get(a.ID).UpdatedAt) != dsmtest.Str(stopped.UpdatedAt) {
		t.Errorf("start moved updated_at")
	}

	if log, err := container.Log(ctx, c, a.ID); err != nil || log != buildLog {
		t.Errorf("after stop and start, log is not the build's: %v", err)
	}

	// A rebuild that fails leaves BUILD_FAILED with the old container
	// running. Start and stop act on it but keep BUILD_FAILED and the
	// build's log; only a build that works clears it.
	if err := container.Update(ctx, c, a.ID, broken); err != nil {
		t.Fatalf("update: %v", err)
	}

	if _, err := container.Build(ctx, c, a.ID); client.ErrorCode(err) != container.CodeBuildFailed {
		t.Errorf("a failed rebuild answered %v, want code %d", err, container.CodeBuildFailed)
	}

	failedLog, _ := container.Log(ctx, c, a.ID)

	for _, step := range []struct {
		what    string
		act     func(context.Context, *client.Client, string) (string, error)
		running int
	}{
		{"after the failed rebuild", nil, 1},
		{"after stop", container.Stop, 0},
		{"after start", container.Start, 1},
	} {
		if step.act != nil {
			if _, err := step.act(ctx, c, a.ID); err != nil {
				t.Errorf("%s: %v", step.what, err)
			}
		}

		p := get(a.ID)
		if dsmtest.Str(p.Status) != container.StatusBuildFailed || len(p.ContainerIDs) != 1 || p.Running == nil || *p.Running != step.running {
			t.Errorf("%s: status %s, containers %v, %v running; want BUILD_FAILED, one, %d running", step.what, dsmtest.Str(p.Status), p.ContainerIDs, p.Running, step.running)
		}

		if log, err := container.Log(ctx, c, a.ID); err != nil || log != failedLog || !strings.Contains(log, "registry.invalid") {
			t.Errorf("%s: log is not the failed build's: %v", step.what, err)
		}
	}

	if err := container.Update(ctx, c, a.ID, shorter); err != nil {
		t.Fatalf("update: %v", err)
	}

	if _, err := container.Build(ctx, c, a.ID); err != nil {
		t.Fatalf("build: %v", err)
	}

	status(a.ID, container.StatusRunning)

	// An existing compose file, under a name DSM recognises, is the one
	// create writes to; sent the same bytes, it keeps them.
	crlf := strings.ReplaceAll(sleeper, "\n", "\r\n")
	if _, err := filestation.Upload(ctx, c, root+"/b/docker-compose.yml", []byte(crlf), false, false); err != nil {
		t.Fatalf("upload: %v", err)
	}

	if f, err := container.ShareInfo(ctx, c, root+"/b"); err != nil || f.ComposeName() != "docker-compose.yml" || f.Content != crlf {
		t.Errorf("get_share_info of an existing docker-compose.yml = %+v, %v", f, err)
	}

	b, err := container.Create(ctx, c, nameB, root+"/b", crlf)
	if err != nil {
		t.Fatalf("create in a folder with a compose file: %v", err)
	}

	if _, found, err := filestation.Stat(ctx, c, root+"/b/compose.yaml"); err != nil || found {
		t.Errorf("create wrote compose.yaml next to docker-compose.yml: %v, %v", found, err)
	}

	if got, err := filestation.Download(ctx, c, root+"/b/docker-compose.yml"); err != nil || string(got) != crlf {
		t.Errorf("docker-compose.yml holds %q, %v", got, err)
	}

	// compose.yaml takes precedence over docker-compose.yml.
	if _, err := filestation.Upload(ctx, c, root+"/b/compose.yaml", []byte(shorter), false, false); err != nil {
		t.Fatalf("upload: %v", err)
	}

	if f, err := container.ShareInfo(ctx, c, root+"/b"); err != nil || f.ComposeName() != "compose.yaml" {
		t.Errorf("with two compose files, get_share_info = %+v, %v; want compose.yaml", f, err)
	}

	// DSM then answers compose's warning about the two files as
	// containerIds; they are not containers.
	if p, err := container.Get(ctx, c, b.ID); err != nil || dsmtest.Str(p.Content) != shorter || len(p.ContainerIDs) != 0 || p.Running == nil || *p.Running != 0 {
		t.Errorf("with two compose files, get = %+v, %v; want compose.yaml's content and no containers", p, err)
	}

	if err := filestation.Delete(ctx, c, root+"/b/compose.yaml"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	// DSM's order of preference, whatever order the files came in: each
	// folder gets the file it prefers last.
	for i, pair := range [][2]string{{"compose.yml", "compose.yaml"}, {"docker-compose.yml", "compose.yml"}, {"docker-compose.yaml", "docker-compose.yml"}} {
		dir := fmt.Sprintf("%s/order%d", root, i+1)

		for _, name := range []string{pair[0], pair[1]} {
			if _, err := filestation.Upload(ctx, c, dir+"/"+name, []byte(sleeper), false, false); err != nil {
				t.Fatalf("upload: %v", err)
			}
		}

		if f, err := container.ShareInfo(ctx, c, dir); err != nil || f.ComposeName() != pair[1] {
			t.Errorf("with %s and %s, get_share_info = %+v, %v; want %s", pair[0], pair[1], f, err, pair[1])
		}
	}

	// A failed build answers its code and leaves the output in the log; a
	// project without containers cannot start, and stopping it changes
	// nothing.
	if err := container.Update(ctx, c, b.ID, broken); err != nil {
		t.Fatalf("update: %v", err)
	}

	if _, err := container.Build(ctx, c, b.ID); client.ErrorCode(err) != container.CodeBuildFailed {
		t.Errorf("a build of a missing image answered %v, want code %d", err, container.CodeBuildFailed)
	}

	if log, err := container.Log(ctx, c, b.ID); err != nil || strings.TrimSpace(log) == "" {
		t.Errorf("log after a failed build = %q, %v", log, err)
	}

	status(b.ID, container.StatusBuildFailed)

	if _, err := container.Start(ctx, c, b.ID); client.ErrorCode(err) != container.CodeStartFailed {
		t.Errorf("start of a project without containers answered %v, want code %d", err, container.CodeStartFailed)
	}

	if _, err := container.Stop(ctx, c, b.ID); err != nil {
		t.Errorf("stop of a project without containers: %v", err)
	}

	status(b.ID, container.StatusBuildFailed)

	// Without its compose file, the project is still listed, but get and
	// update fail.
	if err := filestation.Delete(ctx, c, root+"/b/docker-compose.yml"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	if _, found, err := container.Find(ctx, c, nameB); err != nil || !found {
		t.Errorf("without its compose file, find = %v, %v", found, err)
	}

	if _, err := container.Get(ctx, c, b.ID); client.ErrorCode(err) != container.CodeComposeMissing {
		t.Errorf("get without a compose file answered %v, want code %d", err, container.CodeComposeMissing)
	}

	if err := container.Update(ctx, c, b.ID, sleeper); client.ErrorCode(err) != container.CodeUpdateFailed {
		t.Errorf("update without a compose file answered %v, want code %d", err, container.CodeUpdateFailed)
	}

	// A start of a project never built writes no log. While DSM builds a
	// project, it shows BUILDING and refuses delete, stop and update.
	cp, err := container.Create(ctx, c, nameC, root+"/c", slow)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if _, err := container.Start(ctx, c, cp.ID); client.ErrorCode(err) != container.CodeStartFailed {
		t.Errorf("start of a project never built answered %v, want code %d", err, container.CodeStartFailed)
	}

	if _, err := container.Log(ctx, c, cp.ID); client.ErrorCode(err) != container.CodeNoLog {
		t.Errorf("log after a start without containers answered %v, want code %d", err, container.CodeNoLog)
	}

	built := make(chan error, 1)

	go func() {
		_, err := container.Build(ctx, c, cp.ID)
		built <- err
	}()

	building := false
	for deadline := time.Now().Add(20 * time.Second); !building && time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		p, _, err := container.Find(ctx, c, nameC)
		building = err == nil && p.StatusIs(container.StatusBuilding)
	}

	if !building {
		t.Errorf("the build never showed BUILDING")
	}

	busy := map[string]error{
		"delete": container.Delete(ctx, c, cp.ID),
		"update": container.Update(ctx, c, cp.ID, sleeper),
	}
	_, busy["stop"] = container.Stop(ctx, c, cp.ID)

	for what, err := range busy {
		if building && client.ErrorCode(err) != container.CodeBusy {
			t.Errorf("%s during a build answered %v, want code %d", what, err, container.CodeBusy)
		}
	}

	if err := <-built; err != nil {
		t.Errorf("slow build: %v", err)
	}

	status(cp.ID, container.StatusRunning)

	if err := container.Delete(ctx, c, cp.ID); err != nil {
		t.Errorf("delete: %v", err)
	}

	if err := container.Delete(ctx, c, cp.ID); client.ErrorCode(err) != container.CodeNotFound {
		t.Errorf("delete of a deleted project answered %v, want code %d", err, container.CodeNotFound)
	}

	// delete takes a running project with its containers, and leaves the
	// compose file.
	for _, id := range []string{a.ID, b.ID} {
		if err := container.Delete(ctx, c, id); err != nil {
			t.Errorf("delete: %v", err)
		}
	}

	if _, found, err := container.Find(ctx, c, nameA); err != nil || found {
		t.Errorf("after delete, find = %v, %v", found, err)
	}

	if _, err := container.Get(ctx, c, a.ID); client.ErrorCode(err) != container.CodeNotFound {
		t.Errorf("get of a deleted project answered %v, want code %d", err, container.CodeNotFound)
	}

	if _, err := container.Log(ctx, c, a.ID); client.ErrorCode(err) != container.CodeNotFound {
		t.Errorf("log of a deleted project answered %v, want code %d", err, container.CodeNotFound)
	}

	if f, err := container.ShareInfo(ctx, c, root+"/a"); err != nil || f.Content != shorter {
		t.Errorf("after delete, get_share_info = %+v, %v; want the compose file kept", f, err)
	}

	if err := share.Delete(ctx, c, shareName); err != nil {
		t.Errorf("delete shared folder: %v", err)
	}
}

func TestContainerContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake", "/volume1")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Docker.Project.")
}

// The write guard admits a project only when its shared folder, too, has the
// test prefix.
func TestContainerGuardNeedsPrefixedShare(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Shares = []map[string]any{{"name": "docker", "vol_path": "/volume1", "desc": "", "uuid": "uuid-d",
		"hidden": false, "enable_recycle_bin": true, "recycle_bin_admin_only": false}}
	f.AddContainerProject(dsmtest.Prefix+"p", "/docker/app", sleeper, container.StatusRunning, false)

	c, _ := dsmtest.FakeClient(t, f)
	t.Cleanup(func() { _ = c.Close(context.Background()) })

	p, found, err := container.Find(context.Background(), c, dsmtest.Prefix+"p")
	if err != nil || !found {
		t.Fatalf("find = %v, %v", found, err)
	}

	if _, err := container.Stop(context.Background(), c, p.ID); err == nil || client.OutcomeUnknown(err) {
		t.Fatalf("stop of a project outside a prefixed shared folder = %v, want a refusal", err)
	}

	if n := f.Calls("SYNO.Docker.Project.stop"); n != 0 {
		t.Fatalf("stop reached DSM %d times", n)
	}
}

func TestAccContainerContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.ContainerProjects, acctest.Shares)

	contract(t, c, token, acctest.ShareVolume(t, c))
}

func TestTail(t *testing.T) {
	t.Parallel()

	log := "one\n\n" + strings.Repeat("x", 305) + "\r\nthree \nExit Code: 1\n"

	got := container.Tail(log, 3, 300)
	want := []string{strings.Repeat("x", 300) + "…", "three", "Exit Code: 1"}

	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Tail = %q, want %q", got, want)
	}

	if code, ok := container.ExitCode(log); !ok || code != 1 {
		t.Fatalf("ExitCode = %d, %v", code, ok)
	}

	if _, ok := container.ExitCode("no code"); ok {
		t.Fatal("ExitCode found a code in a log without one")
	}

	// Terminal escapes and control characters other than tabs go.
	if got := container.Tail("\x1b[31mError\x1b[0m:\tpull\x07 denied\r\n\x1b[2K\n", 5, 300); strings.Join(got, "|") != "Error:\tpull denied" {
		t.Fatalf("Tail = %q", got)
	}
}

func TestValidName(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]bool{"app": true, "0-a_b": true, "App": false, "-app": false, "_app": false, "a.b": false, "": false} {
		if got := container.ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}
