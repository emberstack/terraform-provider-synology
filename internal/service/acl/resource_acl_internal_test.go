package acl

import (
	"context"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Trouble with the task DSM applies an ACL with only warns when DSM shows the
// entries: the write is judged by what reads back.
func TestWriteWarnsAboutTheTask(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		inject func(*dsmfake.Fake)
		want   string
	}{
		"status unreadable": {func(f *dsmfake.Fake) {
			// 117 is transient, so the status is read again until the budget
			// ends.
			for range 50 {
				f.FailOnce("SYNO.Core.ACL.status", 117)
			}
		}, "Reading DSM ACL task"},
		"still running": {func(f *dsmfake.Fake) { f.KeepACLTasksRunning() }, "DSM ACL task still running"},
		"stop refused":  {func(f *dsmfake.Fake) { f.FailOnce("SYNO.Core.ACL.stop", 101) }, "Ending DSM ACL task"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := context.Background()
			share := dsmtest.Prefix + "media"

			f := dsmfake.New(t)
			f.Shares = []map[string]any{{"name": share, "vol_path": "/volume1", "uuid": "u-1"}}
			f.AddFolder("/" + share + "/films")
			c.inject(f)

			dsm, _ := dsmtest.FakeClient(t, f)
			r := &aclResource{data: &kit.ProviderData{Client: dsm, ReadBackBudget: 10 * time.Millisecond}}

			var s resource.SchemaResponse

			r.Schema(ctx, resource.SchemaRequest{}, &s)

			at := target{nas: "/" + share + "/films", real: "/volume1/" + share + "/films", share: share, uuid: "u-1"}
			desired := []dsmacl.Entry{{
				OwnerType: dsmacl.OwnerEveryone, OwnerName: dsmacl.EveryoneName, Permissions: map[string]bool{"read_data": true},
				ThisFolder: true, ChildFolders: true, ChildFiles: true, AllDescendants: true,
			}}
			plan := aclModel{InheritParent: types.BoolValue(true), Entries: []entryModel{fromEntry(desired[0])}}
			state := tfsdk.State{Schema: s.Schema, Raw: tftypes.NewValue(s.Schema.Type().TerraformType(ctx), nil)}

			current, err := dsmacl.Get(ctx, dsm, at.real)
			if err != nil {
				t.Fatal(err)
			}

			var diags diag.Diagnostics

			r.write(ctx, at, current, desired, plan, &state, nil, &diags)

			if diags.HasError() || diags.WarningsCount() != 1 || diags.Warnings()[0].Summary() != c.want {
				t.Errorf("diagnostics %v, want one warning %q", diags, c.want)
			}

			var got aclModel
			if d := state.Get(ctx, &got); d.HasError() || len(got.Entries) != 1 || got.ShareUUID.ValueString() != "u-1" {
				t.Errorf("state holds %+v, %v", got, d)
			}
		})
	}
}
