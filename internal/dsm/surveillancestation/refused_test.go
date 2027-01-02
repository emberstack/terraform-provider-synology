package surveillancestation_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Surveillance Station answers 105 now and then to every camera and time
// lapse read of a session it otherwise serves. Such a read is sent again after
// a wait, in the same session; only the last read may move to a fresh one.
func TestSurveillanceStationRefusedSessionIsReadAgain(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddCamera("tfacc-cam", "HIKVISION", "DS-2CD2043G0-I")

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	if _, err := surveillancestation.Cameras(ctx, c); err != nil {
		t.Fatal(err)
	}

	logins := f.Logins()

	// Refused once: read again in the same session.
	f.FailOnce("SYNO.SurveillanceStation.Camera.List", 105)

	if cameras, err := surveillancestation.Cameras(ctx, c); err != nil || len(cameras) != 1 {
		t.Fatalf("cameras after a refused read = %v, %v", cameras, err)
	}

	if f.Logins() != logins {
		t.Fatalf("signed in %d more times, want none", f.Logins()-logins)
	}

	// Refused through every wait: the last read moves to a fresh session.
	for range 4 {
		f.FailOnce("SYNO.SurveillanceStation.TimeLapse.ListTask", 105)
	}

	if _, err := surveillancestation.TimeLapses(ctx, c); err != nil {
		t.Fatalf("time lapse tasks after refused reads: %v", err)
	}

	if f.Logins() != logins+1 {
		t.Fatalf("signed in %d more times, want 1", f.Logins()-logins)
	}
}

// A list refused in every session and after every wait is reported, with
// what Surveillance Station's 105 means.
func TestSurveillanceStationRefusedEveryTimeIsReported(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)

	for range 5 {
		f.FailOnce("SYNO.SurveillanceStation.Camera.List", 105)
	}

	_, err := surveillancestation.Cameras(context.Background(), c)
	if client.ErrorCode(err) != 105 || !strings.Contains(err.Error(), "refused the session") {
		t.Fatalf("error = %v, want 105 saying Surveillance Station refused the session", err)
	}

	if n := f.Calls("SYNO.SurveillanceStation.Camera.List"); n != 5 {
		t.Fatalf("List sent %d times, want 5: four reads, the last also in a fresh session", n)
	}
}
