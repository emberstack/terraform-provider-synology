package delegation_test

import (
	"context"
	"slices"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/delegation"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how SYNO.Core.ActionPriv answers the calls the provider makes,
// including the refusals it relies on.
func contract(t *testing.T, c *client.Client, token string) {
	t.Helper()

	ctx := context.Background()
	u, g, missing := dsmtest.Prefix+token+"-u", dsmtest.Prefix+token+"-g", dsmtest.Prefix+token+"-missing"

	roles, err := delegation.Roles(ctx, c)
	if err != nil || !slices.Equal(roles, delegation.KnownRoles) {
		t.Errorf("roles = %v, %v; want %v", roles, err, delegation.KnownRoles)
	}

	if err := user.Create(ctx, c, u, user.Account{Password: client.NewSecret(acctest.Password(t))}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	if err := group.Create(ctx, c, g, ""); err != nil {
		t.Fatalf("create group: %v", err)
	}

	if got, err := delegation.Get(ctx, c, delegation.TypeUser, u); err != nil || len(got) != 0 {
		t.Errorf("roles of a new user = %v, %v", got, err)
	}

	if err := delegation.Set(ctx, c, delegation.TypeUser, u, []string{"system_monitoring", "service"}, nil); err != nil {
		t.Errorf("set: %v", err)
	}

	if got, err := delegation.Get(ctx, c, delegation.TypeUser, u); err != nil || !slices.Equal(got, []string{"service", "system_monitoring"}) {
		t.Errorf("after set, roles = %v, %v", got, err)
	}

	// Removing a role the principal does not hold changes nothing.
	if err := delegation.Set(ctx, c, delegation.TypeUser, u, nil, []string{"service", "login"}); err != nil {
		t.Errorf("set: %v", err)
	}

	if got, err := delegation.Get(ctx, c, delegation.TypeUser, u); err != nil || !slices.Equal(got, []string{"system_monitoring"}) {
		t.Errorf("after removing, roles = %v, %v", got, err)
	}

	if err := delegation.Set(ctx, c, delegation.TypeGroup, g, []string{"shared_folder"}, nil); err != nil {
		t.Errorf("set group: %v", err)
	}

	if got, err := delegation.Get(ctx, c, delegation.TypeGroup, g); err != nil || !slices.Equal(got, []string{"shared_folder"}) {
		t.Errorf("group roles = %v, %v", got, err)
	}

	// A principal DSM does not have.
	if _, err := delegation.Get(ctx, c, delegation.TypeUser, missing); client.ErrorCode(err) != delegation.CodeReadFailed {
		t.Errorf("get of a missing user answered %v, want code %d", err, delegation.CodeReadFailed)
	}

	if err := delegation.Set(ctx, c, delegation.TypeUser, missing, []string{"service"}, nil); client.ErrorCode(err) != delegation.CodeWriteFailed {
		t.Errorf("set of a missing user answered %v, want code %d", err, delegation.CodeWriteFailed)
	}

	if err := user.Delete(ctx, c, u); err != nil {
		t.Errorf("delete user: %v", err)
	}

	if err := group.Delete(ctx, c, g); err != nil {
		t.Errorf("delete group: %v", err)
	}
}

func TestDelegationContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c, "fake")

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.ActionPriv.")
}

func TestAccDelegationContract(t *testing.T) {
	c, token := acctest.Setup(t, acctest.Users, acctest.Groups)

	contract(t, c, token)
}
