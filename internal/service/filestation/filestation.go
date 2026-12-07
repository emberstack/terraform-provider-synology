// Package filestation holds synology_filestation_folder and
// synology_filestation_file: folders and files inside shared folders, through
// File Station.
package filestation

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a File
// Station write.
const readBackBudget = 30 * time.Second

type pathIdentityModel struct {
	Path types.String `tfsdk:"path"`
}

// checkPath reports an invalid configured path.
func checkPath(v types.String, diags *diag.Diagnostics) {
	if v.IsNull() || v.IsUnknown() {
		return
	}

	if why := dsmfilestation.CheckPath(v.ValueString()); why != "" {
		diags.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
	}
}

// importPath imports by path, given as the ID or the identity, refusing one
// that cannot be a managed path.
func importPath(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	p := req.ID
	if p == "" && req.Identity != nil {
		var identity pathIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		p = identity.Path.ValueString()
	}

	if why := dsmfilestation.CheckPath(p); why != "" {
		resp.Diagnostics.AddError("Invalid import path", "The path to import starts with its shared folder; it "+why+".")
	}

	if resp.Diagnostics.HasError() {
		return
	}

	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("path"), path.Root("path"), req, resp)
}

// shareUnavailable reports whether the shared folder p lies in is missing as
// File Station sees it. DSM reports every path under a missing or unmounted
// shared folder missing too, so then a missing p says nothing about p.
func shareUnavailable(ctx context.Context, c *client.Client, p string) (bool, error) {
	_, found, err := dsmfilestation.Stat(ctx, c, dsmfilestation.ShareRoot(p))

	return !found, err
}

// holdOrForget handles a path that read as missing for a resource that was
// seen on DSM before (seen): while its shared folder is unavailable, it stays
// in state with a warning; otherwise it leaves state. It reports whether the
// resource was held.
func holdOrForget(ctx context.Context, c *client.Client, p string, seen bool, diags *diag.Diagnostics) bool {
	if !seen {
		return false
	}

	unavailable, err := shareUnavailable(ctx, c, p)
	if err != nil {
		kit.AddError(diags, "Reading DSM shared folder", err)
		return true
	}

	if unavailable {
		diags.AddWarning("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list shared folder %s, so %q cannot be read. It stays in state unchanged; once the shared folder "+
				"is back, the next plan reads it again. If the shared folder is gone for good, remove this resource from Terraform.",
				dsmfilestation.ShareRoot(p), p))
	}

	return unavailable
}

// refuseWhileUnavailable stops a delete of a path that read as missing while
// its shared folder is unavailable: the path may still be there, and
// forgetting it would leave it unmanaged once the shared folder is back.
func refuseWhileUnavailable(ctx context.Context, c *client.Client, p string, diags *diag.Diagnostics) {
	unavailable, err := shareUnavailable(ctx, c, p)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM shared folder before delete", err)
	case unavailable:
		diags.AddError("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list shared folder %s, so %q cannot be deleted or confirmed gone. Retry once the shared folder is back, "+
				"or forget it with a removed block (lifecycle { destroy = false }).", dsmfilestation.ShareRoot(p), p))
	}
}

func parentMissingDetail(p string) string {
	parent, _ := dsmfilestation.Split(p)

	return "Folder " + parent + " does not exist. Create it first, for example with a synology_filestation_folder resource that this one refers to, " +
		"or set create_parents = true to have DSM create it (folders created that way are not managed by Terraform)."
}
