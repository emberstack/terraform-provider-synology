package network_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/network"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// contract is how the network APIs answer the reads the provider makes. It
// changes nothing.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	interfaces, err := network.Interfaces(ctx, c)
	if err != nil {
		t.Fatalf("interfaces: %v", err)
	}

	var eth *network.Interface

	for i := range interfaces {
		if interfaces[i].Name == "eth0" {
			eth = &interfaces[i]
		}
	}

	if eth == nil {
		t.Fatalf("interfaces %+v lack eth0", interfaces)
	}

	if eth.Type == nil || eth.Status == nil || eth.DHCP == nil || eth.MTU == nil || eth.MAC == nil || eth.IPv6 == nil {
		t.Errorf("eth0 = %+v; want its type, status, DHCP flag, MTU, MAC and IPv6 list", *eth)
	}

	if _, err := network.Bonds(ctx, c); err != nil {
		t.Errorf("bonds: %v", err)
	}

	if _, err := network.OpenVSwitch(ctx, c); err != nil {
		t.Errorf("Open vSwitch: %v", err)
	}
}

func TestNetworkContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.Network.", "SYNO.Core.System.info.v1.")
}

// TestAccNetworkContract reads only, so it needs no write opt-in.
func TestAccNetworkContract(t *testing.T) {
	acctest.PreCheck(t)

	contract(t, acctest.Client(t))
}
