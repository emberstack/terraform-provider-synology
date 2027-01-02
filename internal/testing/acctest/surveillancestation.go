package acctest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmsurveillancestation "github.com/emberstack/terraform-provider-synology/internal/dsm/surveillancestation"
)

// SurveillanceStationTimeLapses are Surveillance Station's time lapse tasks,
// those deleted with their videos kept included. A name stands for every task
// that has it: Delete removes each with its videos, and Find reports any left.
var SurveillanceStationTimeLapses = Kind{
	Name: "time lapse task",
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		tasks, err := dsmsurveillancestation.TimeLapses(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(tasks))
		for _, t := range tasks {
			names = append(names, t.Name)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		tasks, err := dsmsurveillancestation.TimeLapsesNamed(ctx, c, name)
		if err != nil {
			return err
		}

		var errs []error

		for _, t := range tasks {
			errs = append(errs, dsmsurveillancestation.DeleteTimeLapse(ctx, c, t.ID, false))
		}

		return errors.Join(errs...)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		tasks, err := dsmsurveillancestation.TimeLapsesNamed(ctx, c, name)
		return len(tasks) > 0, err
	},
}

// SurveillanceStationCameras are Surveillance Station's cameras, those deleted with
// their recordings kept included. A name stands for every camera that has it:
// Delete removes each with its recordings, and Find reports any left. The time
// lapse tasks are swept first: deleting a camera deletes none of its tasks.
var SurveillanceStationCameras = Kind{
	Name:   "camera",
	Before: []Kind{SurveillanceStationTimeLapses},
	Names: func(ctx context.Context, c *client.Client) ([]string, error) {
		cameras, err := dsmsurveillancestation.Cameras(ctx, c)
		if err != nil {
			return nil, err
		}

		names := make([]string, 0, len(cameras))
		for _, cam := range cameras {
			names = append(names, cam.Name)
		}

		return names, nil
	},
	Delete: func(ctx context.Context, c *client.Client, name string) error {
		cameras, err := dsmsurveillancestation.CamerasNamed(ctx, c, name)
		if err != nil {
			return err
		}

		var errs []error

		for _, cam := range cameras {
			errs = append(errs, dsmsurveillancestation.DeleteCamera(ctx, c, cam.ID, false))
		}

		return errors.Join(errs...)
	},
	Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		cameras, err := dsmsurveillancestation.CamerasNamed(ctx, c, name)
		return len(cameras) > 0, err
	},
}

// PreCheckCameraLicense skips a test that adds a camera on a DSM whose
// Surveillance Station has no camera licence free: a virtual DSM comes with
// none. It fails the test when Surveillance Station cannot be read, as on a
// DSM without the package.
func PreCheckCameraLicense(t *testing.T, c *client.Client) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	licenses, err := dsmsurveillancestation.ReadLicenses(ctx, c)
	if err != nil {
		t.Fatalf("reading Surveillance Station's licences: %v", err)
	}

	if licenses.Free() < 1 {
		t.Skipf("Surveillance Station has no camera licence free (%d of %d used): add one to run this test", licenses.Used, licenses.Total)
	}
}
