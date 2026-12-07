package group_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.Group answers the calls the provider makes,
// including the refusals it relies on.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	name, missing := dsmtest.Prefix+token+"-g", dsmtest.Prefix+token+"-missing"

	if err := group.Create(ctx, c, name, "contract"); err != nil {
		t.Fatalf("create: %v", err)
	}

	g, found, err := group.Find(ctx, c, name)
	if err != nil || !found || dsmtest.Str(g.Name) != name || g.GID == nil || dsmtest.Str(g.Description) != "contract" {
		t.Fatalf("after create, find = %+v, %v, %v", g, found, err)
	}

	if err := group.Create(ctx, c, name, ""); client.ErrorCode(err) != group.CodeExists {
		t.Errorf("a duplicate create answered %v, want code %d", err, group.CodeExists)
	}

	if err := group.Set(ctx, c, name, "changed"); err != nil {
		t.Errorf("set: %v", err)
	}

	if g, _, err := group.Find(ctx, c, name); err != nil || dsmtest.Str(g.Description) != "changed" {
		t.Errorf("after set, description = %s, %v", dsmtest.Str(g.Description), err)
	}

	// get answers a name it does not know without failing: the group is
	// missing from the reply, and only the list decides absence.
	var reply struct {
		Groups []map[string]any `json:"groups"`
		Errors []map[string]any `json:"errors"`
	}

	if err := c.Call(ctx, group.MethodGet, client.Params{"name": []string{missing}}, &reply); err != nil || len(reply.Groups) != 0 || len(reply.Errors) != 1 {
		t.Errorf("get of a missing name = %+v, %v; want no groups and one error entry", reply, err)
	}

	members(t, c, name, missing)

	if err := group.Delete(ctx, c, missing); client.ErrorCode(err) != group.CodeNotFound {
		t.Errorf("a delete of a missing group answered %v, want code %d", err, group.CodeNotFound)
	}

	if err := group.Delete(ctx, c, name); err != nil {
		t.Errorf("delete: %v", err)
	}

	if _, found, err := group.Find(ctx, c, name); err != nil || found {
		t.Errorf("after delete, found = %v, %v", found, err)
	}
}

func TestGroupContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Group.")
}

func TestAccGroupContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Groups, acctest.Users)

	contract(t, c, token)
}

// members is how SYNO.Core.Group.Member answers: change acts before it
// answers, ignores names that are no user, and both methods answer 3205 for
// a missing group.
func members(t *testing.T, c *client.Client, name, missing string) {
	t.Helper()

	ctx := context.Background()
	u := name + "-u"

	if err := user.Create(ctx, c, u, client.NewSecret("Tf#9Aa"+strings.ReplaceAll(u, "-", "!")), "", ""); err != nil {
		t.Fatalf("create user: %v", err)
	}

	defer func() {
		if err := user.Delete(ctx, c, u); err != nil {
			t.Errorf("delete user: %v", err)
		}
	}()

	if got, err := group.Members(ctx, c, name); err != nil || len(got) != 0 {
		t.Errorf("members of a new group = %v, %v", got, err)
	}

	if err := group.ChangeMembers(ctx, c, name, []string{u, missing}, nil); err != nil {
		t.Errorf("change: %v", err)
	}

	if got, err := group.Members(ctx, c, name); err != nil || !slices.Equal(got, []string{u}) {
		t.Errorf("after adding %s and a name that is no user, members = %v, %v", u, got, err)
	}

	if users, err := group.Members(ctx, c, "users"); err != nil || !slices.Contains(users, u) {
		t.Errorf("members of users = %v, %v; want every user", users, err)
	}

	if err := group.ChangeMembers(ctx, c, name, nil, []string{u}); err != nil {
		t.Errorf("change: %v", err)
	}

	if got, err := group.Members(ctx, c, name); err != nil || len(got) != 0 {
		t.Errorf("after removing %s, members = %v, %v", u, got, err)
	}

	if _, err := group.Members(ctx, c, missing); client.ErrorCode(err) != group.CodeNotFound {
		t.Errorf("members of a missing group answered %v, want code %d", err, group.CodeNotFound)
	}

	if err := group.ChangeMembers(ctx, c, missing, []string{u}, nil); client.ErrorCode(err) != group.CodeNotFound {
		t.Errorf("a change of a missing group answered %v, want code %d", err, group.CodeNotFound)
	}
}
