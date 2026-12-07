package snmp_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/snmp"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func str(s string) *string { return &s }

// contract is how SYNO.Core.SNMP answers the calls the provider makes,
// starting from SNMP off, as on the test DSM.
func contract(t *testing.T, c *client.Client) {
	t.Helper()

	ctx := context.Background()

	before, err := snmp.Get(ctx, c)
	if err != nil || before.On() {
		t.Fatalf("SNMP = %+v, %v; the contract starts from SNMP off", before, err)
	}

	// A write of the switches as they are.
	if err := snmp.Set(ctx, c, snmp.Write{}); err != nil {
		t.Errorf("set of SNMP off: %v", err)
	}

	// On with neither protocol, and SNMPv3 without its user and password,
	// are refused.
	if err := snmp.Set(ctx, c, snmp.Write{Enabled: true}); client.ErrorCode(err) != snmp.CodeInvalid {
		t.Errorf("SNMP on without a protocol answered %v, want code %d", err, snmp.CodeInvalid)
	}

	if err := snmp.Set(ctx, c, snmp.Write{Enabled: true, V3Enabled: true}); client.ErrorCode(err) != snmp.CodeInvalid {
		t.Errorf("SNMPv3 on without user and password answered %v, want code %d", err, snmp.CodeInvalid)
	}

	user := dsmtest.Prefix + "snmp"
	if err := snmp.Set(ctx, c, snmp.Write{
		Enabled: true, V3Enabled: true, V3User: &user, V3AuthProtocol: str("SHA"), V3AuthPassword: client.NewSecret(dsmtest.Prefix + "pass-1"),
		Location: str(dsmtest.Prefix + "lab"),
	}); err != nil {
		t.Fatalf("SNMPv3 on: %v", err)
	}

	if s, err := snmp.Get(ctx, c); err != nil || !s.V3On() || dsmtest.Str(s.V3User) != user || dsmtest.Str(s.V3AuthProtocol) != "SHA" ||
		dsmtest.Str(s.Location) != dsmtest.Prefix+"lab" || s.V3Privacy == nil {
		t.Errorf("after SNMPv3 on = %+v, %v", s, err)
	}

	// Without the password, DSM keeps it.
	if err := snmp.Set(ctx, c, snmp.Write{Enabled: true, V3Enabled: true, Contact: str(dsmtest.Prefix + "ops")}); err != nil {
		t.Errorf("set without the password: %v", err)
	}

	if s, err := snmp.Get(ctx, c); err != nil || !s.V3On() || dsmtest.Str(s.Contact) != dsmtest.Prefix+"ops" {
		t.Errorf("after a set without the password = %+v, %v", s, err)
	}

	// Off with the switches sent: the SNMPv3 user stays.
	if err := snmp.Set(ctx, c, snmp.Write{}); err != nil {
		t.Errorf("SNMP off: %v", err)
	}

	if s, err := snmp.Get(ctx, c); err != nil || s.On() || s.V3On() || dsmtest.Str(s.V3User) != user {
		t.Errorf("after SNMP off = %+v, %v; want off with the user kept", s, err)
	}

	// While off, DSM ignores the descriptive fields.
	if err := snmp.Set(ctx, c, snmp.Write{Location: str(dsmtest.Prefix + "ignored")}); err != nil {
		t.Errorf("set of a location while off: %v", err)
	}

	if s, err := snmp.Get(ctx, c); err != nil || dsmtest.Str(s.Location) != dsmtest.Prefix+"lab" {
		t.Errorf("location while off = %s, %v; want it unchanged", dsmtest.Str(s.Location), err)
	}
}

func TestSNMPContract(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, recordings := dsmtest.FakeClient(t, f)

	contract(t, c)

	if err := c.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	dsmtest.CheckShapes(t, recordings, "SYNO.Core.SNMP.")
}

func TestAccSNMPContract(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, _ := acctest.Setup(t)
	acctest.SNMPSnapshot(t, c)

	contract(t, c)
}
