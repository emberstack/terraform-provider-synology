package share

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// recycleBinBudget bounds how long the action waits for DSM to finish
// emptying a recycle bin.
const recycleBinBudget = 10 * time.Minute

var (
	_ action.ActionWithConfigure      = (*shareRecycleBinEmptyAction)(nil)
	_ action.ActionWithValidateConfig = (*shareRecycleBinEmptyAction)(nil)
)

// NewShareRecycleBinEmptyAction returns the synology_share_recycle_bin_empty
// action.
func NewShareRecycleBinEmptyAction() action.Action {
	return &shareRecycleBinEmptyAction{}
}

type shareRecycleBinEmptyAction struct {
	data *kit.ProviderData
}

type recycleBinEmptyModel struct {
	Share types.String `tfsdk:"share"`
}

func (a *shareRecycleBinEmptyAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_recycle_bin_empty"
}

func (a *shareRecycleBinEmptyAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Empties one shared folder's recycle bin (Control Panel > Shared Folder > Action > Empty recycle bin), deleting " +
			"everything in its `#recycle` folder for good, and waits up to 10 minutes for DSM to finish. It never empties every " +
			"shared folder's recycle bin. Emptying the recycle bin of the built-in `homes` shared folder has not been verified on a DSM. " +
			"Needs Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"share": schema.StringAttribute{Description: "Shared folder whose recycle bin is emptied.", Required: true},
		},
	}
}

func (a *shareRecycleBinEmptyAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	a.data = data
}

func (a *shareRecycleBinEmptyAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var config recycleBinEmptyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if v := config.Share; kit.Known(v) && v.ValueString() == "" {
		resp.Diagnostics.AddAttributeError(path.Root("share"), "Missing shared folder", "Name the shared folder whose recycle bin is emptied.")
	}
}

func (a *shareRecycleBinEmptyAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config recycleBinEmptyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, name := a.data.Client, config.Share.ValueString()

	if _, found, err := dsmshare.Find(ctx, c, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	} else if !found {
		resp.Diagnostics.AddAttributeError(path.Root("share"), "No such shared folder", fmt.Sprintf("DSM lists no shared folder named %q.", name))
		return
	}

	if err := dsmshare.EmptyRecycleBin(ctx, c, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Emptying DSM recycle bin", err)
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: fmt.Sprintf("DSM is emptying the recycle bin of %s", name)})

	// DSM reports one flag for every cleanup it runs, so another cleanup
	// running at the same time extends the wait.
	done, err := kit.Converge(ctx, a.data.Budget(recycleBinBudget), func(ctx context.Context) (bool, error) {
		cleaning, err := dsmshare.RecycleBinCleaning(ctx, c)
		return !cleaning, err
	})

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM recycle-bin cleanup", err)
	case !done:
		resp.Diagnostics.AddError("DSM is still emptying the recycle bin",
			fmt.Sprintf("DSM started emptying the recycle bin of %q, but still reported a cleanup after %s. It goes on in the background.",
				name, recycleBinBudget))
	}
}
