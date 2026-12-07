package ddns_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/ddns"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the DDNS read APIs answer. Values are not checked, and
// never logged: they are the test DSM's addresses.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	addresses, err := ddns.ExternalAddresses(ctx, c)
	if err != nil || len(addresses) == 0 || addresses[0].Type == "" {
		t.Errorf("external addresses: %d, %v; want at least one with a type", len(addresses), err)
	}

	interfaces, err := ddns.Interfaces(ctx, c)
	if err != nil || len(interfaces) == 0 || interfaces[0].Name == "" {
		t.Errorf("interfaces: %d, %v; want at least one with a name", len(interfaces), err)
	}
}

func TestDDNSContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.DDNS")
}

// TestAccDDNSContract only reads, so it needs no write opt-in.
func TestAccDDNSContract(t *testing.T) {
	acctest.PreCheck(t)

	contract(t, acctest.Client(t))
}

func TestNoExternalIPv6(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)

	addresses, err := ddns.ExternalAddresses(context.Background(), c)
	if err != nil || len(addresses) != 1 || addresses[0].IPv6 != nil || dsmtest.Str(addresses[0].IPv4) != "192.0.2.10" {
		t.Fatalf("addresses = %+v, %v; want DSM's all-zero IPv6 as none", addresses, err)
	}
}
