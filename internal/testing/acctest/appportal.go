package acctest

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
)

// SkipUnlessAliasRestorable skips a test that changes File Station's login
// portal alias when DSM's alias is set and does not start with Prefix: the
// write guard refuses every other alias, so the test could not put it back.
func SkipUnlessAliasRestorable(t *testing.T, c *client.Client) {
	t.Helper()

	app, err := dsmappportal.GetApplication(context.Background(), c, dsmappportal.FileStationID)
	if err != nil {
		t.Fatalf("reading File Station's alias: %v", err)
	}

	if app.Alias != nil && !strings.HasPrefix(*app.Alias, Prefix) {
		t.Skipf("File Station has a login portal alias in DSM that does not start with %s; the write guard would refuse to put it "+
			"back after the test, so the test does not change it", Prefix)
	}
}

// ReverseProxyRules are Login Portal reverse proxy rules, named by their
// description. DSM does not keep descriptions unique, so deleting a name
// deletes every rule that carries it.
var ReverseProxyRules = Kind{
	Name: "reverse proxy rule",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		rules, err := dsmappportal.Rules(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(rules))
		for _, r := range rules {
			names = append(names, r.Description)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		rules, err := dsmappportal.Rules(ctx, c)
		if err != nil {
			return err
		}

		for _, r := range rules {
			if r.Description == name {
				if err := dsmappportal.DeleteRule(ctx, c, r.UUID); err != nil {
					return err
				}
			}
		}

		return nil
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		rules, err := dsmappportal.Rules(ctx, c)
		if err != nil {
			return false, err
		}

		for _, r := range rules {
			if r.Description == name {
				return true, nil
			}
		}

		return false, nil
	},
}

// AccessControlProfiles are Login Portal access control profiles. Rules that
// refer to them go first.
var AccessControlProfiles = Kind{
	Name: "access control profile",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		profiles, err := dsmappportal.Profiles(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(profiles))
		for _, p := range profiles {
			names = append(names, p.Name)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		profiles, err := dsmappportal.Profiles(ctx, c)
		if err != nil {
			return err
		}

		for _, p := range profiles {
			if p.Name == name {
				return dsmappportal.DeleteProfile(ctx, c, p.UUID)
			}
		}

		return nil
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		profiles, err := dsmappportal.Profiles(ctx, c)
		if err != nil {
			return false, err
		}

		for _, p := range profiles {
			if p.Name == name {
				return true, nil
			}
		}

		return false, nil
	},
	Before: []Kind{ReverseProxyRules},
}
