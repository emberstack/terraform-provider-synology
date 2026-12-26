package snmp_test

import (
	"crypto/rand"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

func liveSNMP(body string) string {
	return acctest.LiveConfig("resource \"synology_snmp\" \"test\" {\n" + body + "}\n")
}

// TestAccSNMP turns on the SNMP agent with SNMPv3 and puts SNMP back off,
// as the test DSM has it.
func TestAccSNMP(t *testing.T) {
	acctest.PreCheckSettings(t)

	c, token := acctest.Setup(t)
	acctest.SNMPSnapshot(t, c)

	v3 := `  enabled                     = true
  v3_enabled                  = true
  v3_username                 = "` + acctest.Prefix + token + `"
  v3_auth_protocol            = "SHA"
  v3_auth_password_wo         = "` + rand.Text() + `"
  v3_auth_password_wo_version = 1
  location                    = "tfacc-lab"
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.LiveFactories(),
		Steps: []resource.TestStep{
			{
				Config: liveSNMP(v3),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "enabled", "true"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "true"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_username", acctest.Prefix+token),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_auth_protocol", "SHA"),
					resource.TestCheckResourceAttr("synology_snmp.test", "location", "tfacc-lab"),
					resource.TestCheckNoResourceAttr("synology_snmp.test", "v3_auth_password_wo"),
				),
			},
			{
				Config: liveSNMP(v3 + "  contact = \"tfacc-ops\"\n"),
				Check:  resource.TestCheckResourceAttr("synology_snmp.test", "contact", "tfacc-ops"),
			},
			{
				ResourceName: "synology_snmp.test", ImportState: true, ImportStateId: "snmp",
				ImportStateVerify: true, ImportStateVerifyIgnore: []string{"v3_auth_password_wo_version"},
			},
			{
				Config:       liveSNMP("  enabled = true\n  v3_enabled = true\n"),
				ResourceName: "synology_snmp.test", ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity,
			},
			{
				Config: liveSNMP("  enabled = false\n"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("synology_snmp.test", "enabled", "false"),
					resource.TestCheckResourceAttr("synology_snmp.test", "v3_enabled", "false"),
				),
			},
		},
	})
}
