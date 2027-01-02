package pkgcenter

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

func TestFromSynology(t *testing.T) {
	t.Parallel()

	syno, other := "syno", "other"

	for _, tc := range []struct {
		name   string
		source *string
		want   bool
	}{
		{"Synology's", &syno, true},
		{"another source's", &other, false},
		// The catalogue is asked for Synology's packages only.
		{"without a source", nil, true},
	} {
		if got := (CatalogEntry{Source: tc.source}).FromSynology(); got != tc.want {
			t.Errorf("a package %s: FromSynology() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Package Center asks no volume for a package whose catalogue install type is
// system or system_hidden; the installed list is read the same way.
func TestSystemInstallType(t *testing.T) {
	t.Parallel()

	system, hidden, none, other := InstallTypeSystem, InstallTypeSystemHidden, "", "System"

	for _, tc := range []struct {
		name        string
		installType *string
		want        bool
	}{
		{"system", &system, true},
		{"system_hidden", &hidden, true},
		{"empty", &none, false},
		{"another case", &other, false},
		{"without one", nil, false},
	} {
		if got := (CatalogEntry{InstallType: tc.installType}).System(); got != tc.want {
			t.Errorf("a catalogue entry with install type %s: System() = %v, want %v", tc.name, got, tc.want)
		}

		if got := (Package{InstallType: tc.installType}).System(); got != tc.want {
			t.Errorf("an installed package with install type %s: System() = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUntilDeadline(t *testing.T) {
	t.Parallel()

	timeout := func(left time.Duration) time.Duration {
		ctx, cancel := context.WithTimeout(context.Background(), left)
		defer cancel()

		return untilDeadline(ctx, MethodStop).Timeout
	}

	if got := timeout(time.Hour); got <= 59*time.Minute || got > time.Hour {
		t.Errorf("with an hour left, a stop may take %s, want about an hour", got)
	}

	// The context itself ends a call whose caller allows less.
	if got := timeout(time.Minute); got != actionTimeout {
		t.Errorf("with a minute left, the method's timeout is %s, want its own %s", got, actionTimeout)
	}

	if got := untilDeadline(context.Background(), MethodStop).Timeout; got != actionTimeout {
		t.Errorf("without a deadline, the method's timeout is %s, want its own %s", got, actionTimeout)
	}
}

// A policy the package does not know is refused before anything is sent, with
// an error whose text can be shown.
func TestSetSettingsUnknownPolicy(t *testing.T) {
	t.Parallel()

	err := SetSettings(context.Background(), nil, SettingsChange{AutoUpdate: "latest"})

	var refused *client.RequestError
	if !errors.As(err, &refused) || !client.IsSafe(err) {
		t.Errorf("SetSettings with an unknown policy = %v, want a client.RequestError", err)
	}
}
