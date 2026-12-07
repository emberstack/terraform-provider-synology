package client_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// TestNotAdministrator: DSM answers 105 to a call the signed-in account may
// not make, which for the provider's calls means the account is not an
// administrator; the error says so.
func TestNotAdministrator(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c := fakeClient(t, f)

	f.AddAPI("SYNO.Test.Own", dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) { return nil, client.CodeNoPermission })

	f.FailOnce("SYNO.Core.Share.list", client.CodeNoPermission)

	_, err := share.List(context.Background(), c)
	if client.ErrorCode(err) != client.CodeNoPermission || !client.NotAdministrator(err) {
		t.Fatalf("error = %v, want code 105 reported as a missing administrator right", err)
	}

	if !strings.Contains(err.Error(), "DSM error 105") || !strings.Contains(err.Error(), "must be a member of the administrators group") {
		t.Errorf("error %q does not say the account must be in the administrators group", err)
	}

	if !client.IsSafe(err) || client.OutcomeUnknown(err) || client.Transient(err) {
		t.Errorf("105 must be a safe refusal: %v", err)
	}

	// A method that gives 105 a meaning of its own keeps it.
	own := client.Method{API: "SYNO.Test.Own", Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead,
		Codes: map[int]string{client.CodeNoPermission: "the method's own meaning"}}

	err = c.Call(context.Background(), own, nil, nil)
	if client.NotAdministrator(err) || !strings.Contains(err.Error(), "the method's own meaning") {
		t.Errorf("error = %v, want the method's own meaning of 105", err)
	}

	if client.NotAdministrator(nil) {
		t.Error("NotAdministrator(nil) = true")
	}
}
