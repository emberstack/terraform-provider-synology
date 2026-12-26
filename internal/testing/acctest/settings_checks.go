package acctest

import (
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// FakeHolds checks one value of the fake's setting group api.
func FakeHolds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

// FakeSent checks the parameter names of the latest request to apiMethod.
func FakeSent(f *dsmfake.Fake, apiMethod string, want ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.LastKeys(apiMethod); !slices.Equal(got, want) {
			return fmt.Errorf("the last %s sent %v, want %v", apiMethod, got, want)
		}

		return nil
	}
}

// FakeCalls checks how many requests apiMethod got.
func FakeCalls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(apiMethod); got != want {
			return fmt.Errorf("%d %s calls, want %d", got, apiMethod, want)
		}

		return nil
	}
}
