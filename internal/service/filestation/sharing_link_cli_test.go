package filestation_test

import (
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
)

// A sharing link's id opens the link for anyone who has it. Neither an apply
// nor a later plan's refresh prints it in the Terraform CLI's human output.
func TestFileStationSharingLinkIDInCLIOutput(t *testing.T) {
	f := fileStationFake(t)
	f.AddFolder("/tfacc-s/docs")

	run := acctest.TerraformCLI(t, f, linkConfig(f, "  public = true"))

	apply, applyErr := run("apply", "-auto-approve", "-no-color")

	ids := f.LinkIDs()
	if len(ids) != 1 {
		t.Fatalf("%d links after apply: %v", len(ids), applyErr)
	}

	plan, planErr := run("plan", "-no-color")

	for _, tc := range []struct {
		name, out string
		err       error
	}{{"apply", apply, applyErr}, {"plan", plan, planErr}} {
		if tc.err != nil {
			t.Errorf("terraform %s: %v\n%s", tc.name, tc.err, strings.ReplaceAll(tc.out, ids[0], "<LINK-ID>"))
		}

		if !strings.Contains(tc.out, "synology_filestation_sharing_link") {
			t.Errorf("terraform %s did not name the sharing link", tc.name)
		}

		if strings.Contains(tc.out, ids[0]) {
			t.Errorf("terraform %s printed the sharing link's id", tc.name)
		}
	}
}
