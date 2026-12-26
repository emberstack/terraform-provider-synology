package filestation

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// The destroy plan of a folder with force_destroy warns when the folder has
// contents, and only then. The test framework does not show warnings, so this
// calls ModifyPlan itself.
func TestFileStationFolderDestroyPlanWarnsOfContents(t *testing.T) {
	t.Parallel()

	contents := func(f *dsmfake.Fake) {
		f.AddFile("/tfacc-s/app/x/data.txt", []byte("x"))
		f.AddFile("/tfacc-s/app/a.txt", []byte("a"))
	}

	for _, tc := range []struct {
		name             string
		protected, force bool
		prepare          func(f *dsmfake.Fake)
		severity         diag.Severity
		// summary is empty when the plan says nothing.
		summary, detail string
	}{
		{"with contents", false, true, contents, diag.SeverityWarning, "Destroying deletes the folder's contents", "the 2 entries in it"},
		{"empty", false, true, func(f *dsmfake.Fake) { f.AddFolder("/tfacc-s/app") }, 0, "", ""},
		{"missing on DSM", false, true, func(*dsmfake.Fake) {}, 0, "", ""},
		{"without force_destroy", false, false, contents, 0, "", ""},
		{"protected", true, true, contents, diag.SeverityError, "Deletion protection is on", "/tfacc-s/app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			f, c := fakeClient(t)
			tc.prepare(f)

			r := &fileStationFolderResource{data: &kit.ProviderData{Client: c}}

			var sr resource.SchemaResponse
			r.Schema(ctx, resource.SchemaRequest{}, &sr)

			null := tftypes.NewValue(sr.Schema.Type().TerraformType(ctx), nil)
			req := resource.ModifyPlanRequest{
				Config: tfsdk.Config{Schema: sr.Schema, Raw: null},
				Plan:   tfsdk.Plan{Schema: sr.Schema, Raw: null},
				State:  tfsdk.State{Schema: sr.Schema, Raw: null},
			}

			if d := req.State.Set(ctx, fileStationFolderResourceModel{
				ID: types.StringValue("/tfacc-s/app"), Path: types.StringValue("/tfacc-s/app"), CreateParents: types.BoolValue(false),
				DeletionProtection: types.BoolValue(tc.protected), ForceDestroy: types.BoolValue(tc.force),
				RealPath: types.StringValue("/volume1/tfacc-s/app"), CreatedTime: types.StringNull(),
			}); d.HasError() {
				t.Fatalf("state: %v", d)
			}

			resp := resource.ModifyPlanResponse{Plan: req.Plan}
			r.ModifyPlan(ctx, req, &resp)

			got := resp.Diagnostics

			if tc.summary == "" {
				if len(got) != 0 {
					t.Errorf("got %v, want no diagnostic", got)
				}

				return
			}

			if len(got) != 1 || got[0].Severity() != tc.severity || got[0].Summary() != tc.summary || !strings.Contains(got[0].Detail(), tc.detail) {
				t.Errorf("got %v, want one %v %q with %q", got, tc.severity, tc.summary, tc.detail)
			}
		})
	}
}
