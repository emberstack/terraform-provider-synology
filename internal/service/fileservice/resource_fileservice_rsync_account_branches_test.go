package fileservice_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// An account that appears between the read and the create (DSM answers
// 6706) is someone else's: nothing is saved.
func TestRsyncAccountCreateRace(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)
	f.FailOnce(apiAccount+".create", 6706)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      accountConfig(f, "tfacc-r", 1),
			ExpectError: regexp.MustCompile(`appeared\s+in\s+DSM\s+while`),
		}},
	})
}

func TestRsyncAccountDelete(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		inject func(f *dsmfake.Fake)
		want   string
		left   []string
	}{
		// DSM answers 6705 for an account already gone: done, once read.
		"already gone": {func(f *dsmfake.Fake) { f.FailAfterOnce(apiAccount+".delete", 6705) }, "", nil},
		// A refusal is read once and reported; the final destroy then deletes it.
		"refused": {func(f *dsmfake.Fake) { f.FailOnce(apiAccount+".delete", 105) }, `Deleting DSM rsync account`, nil},
		// A lost reply is read until the account is gone.
		"lost reply": {func(f *dsmfake.Fake) { f.FailAfterOnce(apiAccount+".delete", 100) }, "", nil},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			withUser(f, "tfacc-r", 1030)

			step := resource.TestStep{
				PreConfig: func() { tc.inject(f) },
				Config:    acctest.FakeConfig(f, "removed {\n  from = "+accountAddress+"\n  lifecycle {\n    destroy = true\n  }\n}\n"),
			}
			if tc.want != "" {
				step.ExpectError = regexp.MustCompile(tc.want)
			}

			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: acctest.FakeFactories(f),
				Steps:                    []resource.TestStep{{Config: accountConfig(f, "tfacc-r", 1)}, step},
			})

			if got := f.RsyncAccounts(); strings.Join(got, ",") != strings.Join(tc.left, ",") {
				t.Errorf("rsync accounts %v, want %v", got, tc.left)
			}

			// A refused delete is retried only by the test's final destroy.
			want := 1
			if tc.want != "" {
				want = 2
			}

			if n := f.Calls(apiAccount + ".delete"); n != want {
				t.Errorf("%d delete calls, want %d", n, want)
			}
		})
	}
}

func TestRsyncAccountPlanRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	withUser(f, "tfacc-r", 1030)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      config(f, accountType, "  user = \"tfacc-r\"\n  password_wo = \""+strings.Repeat("x", 128)+"\"\n  password_wo_version = 1\n"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`at most 127 characters`),
			},
			{Config: accountConfig(f, "tfacc-r", 1)},
			{
				// A new version needs the new password.
				Config:      config(f, accountType, "  user = \"tfacc-r\"\n  password_wo = \"\"\n  password_wo_version = 2\n"),
				ExpectError: regexp.MustCompile(`password_wo_version changed, but password_wo is not set`),
			},
		},
	})

	if n := f.Calls(apiAccount + ".set"); n != 0 {
		t.Errorf("%d set calls; a refused rotation sends nothing", n)
	}
}

// The second part's write failing, after the first succeeded, is reported;
// state follows DSM, and nothing is sent twice.
func TestSettingsSecondPartFails(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.FailOnce(apiTransferLog+".set_level", 120)

	ops := "  smb_operations = {\n    create = true\n    write = true\n    move = true\n    delete = true\n    read = true\n" +
		"    rename = true\n    permission_change = true\n  }\n"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      config(f, "synology_fileservice_transfer_log", "  afp = true\n"+ops),
			ExpectError: regexp.MustCompile(`Writing DSM file transfer log settings`),
		}},
	})

	if f.FileServiceSetting(apiTransferLog, "afp") != true || f.FileServiceSetting("levels", "read") != "0" {
		t.Errorf("DSM afp %v, read level %v; want the first write applied and the second not",
			f.FileServiceSetting(apiTransferLog, "afp"), f.FileServiceSetting("levels", "read"))
	}

	if f.Calls(apiTransferLog+".set") != 1 || f.Calls(apiTransferLog+".set_level") != 1 {
		t.Errorf("a write was sent twice")
	}
}
