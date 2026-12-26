package notification

import (
	"context"
	"fmt"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// idIdentityModel is the identity of a webhook and of a rule template: DSM's
// numeric id.
type idIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

// parseID reads DSM's numeric id of a webhook or rule template.
func parseID(id string) (int64, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	return n, err == nil && n >= 0
}

// importByID imports a resource whose identity and import ID are DSM's
// numeric id.
func importByID(ctx context.Context, what string, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID

	if id == "" && req.Identity != nil {
		var identity idIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		id = identity.ID.ValueString()
	}

	if _, ok := parseID(id); !ok {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import %s by its id, a number; got %q.", what, id))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(id))...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, idIdentityModel{ID: types.StringValue(id)})...)
	}
}

// replacedByName explains a notification object whose name in DSM differs
// from the one in state.
func replacedByName(what string, id int64, inDSM, inState string) string {
	return fmt.Sprintf("DSM's %s with id %d is named %q, but state has %q. The provider cannot tell a %s renamed in DSM from "+
		"another one, so it will not change or delete it. Rename it back in DSM if it is the one Terraform manages; otherwise "+
		"forget it with a removed block (lifecycle { destroy = false }) and import or create the %s again.", what, id, inDSM, inState, what, what)
}
