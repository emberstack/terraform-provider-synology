package security_test

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func config(f *dsmfake.Fake, typ, body string) string {
	return acctest.FakeConfig(f, "resource \""+typ+"\" \"test\" {\n"+body+"}\n")
}

func dsmHas(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.SecuritySetting(api, key); fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func calls(f *dsmfake.Fake, apiMethod string, want int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Calls(apiMethod); got != want {
			return fmt.Errorf("%d calls to %s, want %d", got, apiMethod, want)
		}

		return nil
	}
}

func sent(f *dsmfake.Fake, apiMethod, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := fmt.Sprint(f.LastKeys(apiMethod)); got != want {
			return fmt.Errorf("the last %s sent %s, want %s", apiMethod, got, want)
		}

		return nil
	}
}
