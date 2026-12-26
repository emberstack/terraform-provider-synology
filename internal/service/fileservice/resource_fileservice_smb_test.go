package fileservice_test

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// DSM turns the leases off with op locks; the plan shows them as known after
// apply, so the apply is consistent, and state shows what DSM did.
func TestFileServiceSMBCascade(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	const typ = "synology_fileservice_smb"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: config(f, typ, "  opportunistic_locking = true\n")},
			{
				Config: config(f, typ, "  opportunistic_locking = false\n"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectUnknownValue(typ+".test", tfjsonpath.New("smb2_leases")),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(typ+".test", "smb2_leases", "false"),
					resource.TestCheckResourceAttr(typ+".test", "smb3_directory_leasing", "false"),
					sent(f, apiSMB+".set", "enable_op_lock", "enable_samba"),
				),
			},
			{
				// Turning directory leasing on sends the configured scope
				// with it, so DSM does not reset it.
				Config: config(f, typ, "  opportunistic_locking = true\n  smb3_directory_leasing = true\n  smb3_directory_leasing_scope = \"home_only\"\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					holds(f, apiSMB, "smb3_directory_leasing_scope", "home_only"),
					sent(f, apiSMB+".set", "enable_op_lock", "enable_samba", "enable_smb3_directory_leasing", "smb3_directory_leasing_scope"),
				),
			},
		},
	})
}

// Turning SMB3 directory leasing on with the scope unmanaged keeps DSM's
// scope: DSM resets it to all unless it is sent, so the provider sends the
// current one.
func TestFileServiceSMBLeasingKeepsUnmanagedScope(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetFileServiceSetting(apiSMB, "enable_smb3_directory_leasing", false)
	f.SetFileServiceSetting(apiSMB, "smb3_directory_leasing_scope", "home_only")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: config(f, "synology_fileservice_smb", "  smb3_directory_leasing = true\n"),
			Check: resource.ComposeAggregateTestCheckFunc(
				holds(f, apiSMB, "enable_smb3_directory_leasing", true),
				holds(f, apiSMB, "smb3_directory_leasing_scope", "home_only"),
				resource.TestCheckResourceAttr("synology_fileservice_smb.test", "smb3_directory_leasing_scope", "home_only"),
			),
		}},
	})
}
