// Package filestation manages what File Station shows inside shared folders:
// folders and files and their moves, ISO images built from the configuration,
// mounts of ISO images, sharing links, and reading a path.
package filestation

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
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

// writeOnlyValue reads a write-only attribute from the configuration.
func writeOnlyValue(ctx context.Context, config tfsdk.Config, name string, diags *diag.Diagnostics) types.String {
	var v types.String
	diags.Append(config.GetAttribute(ctx, path.Root(name), &v)...)

	return v
}

// checkPath reports an invalid configured path.
func checkPath(v types.String, diags *diag.Diagnostics) {
	if !kit.Known(v) {
		return
	}

	if why := dsmfilestation.CheckPath(v.ValueString()); why != "" {
		diags.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
	}
}

// importPath imports by path, given as the ID or the identity, refusing one
// that cannot be a managed path.
func importPath(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBy(ctx, "path", dsmfilestation.CheckPath, req, resp)
}

// importBy imports by the path attr holds in state and identity, given as the
// ID or the identity, refusing one check gives a reason against.
func importBy(ctx context.Context, attr string, check func(string) string, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	p := req.ID
	if p == "" && req.Identity != nil {
		var v types.String
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root(attr), &v)...)
		p = v.ValueString()
	}

	if why := check(p); why != "" {
		resp.Diagnostics.AddError("Invalid import path", "The "+attr+" to import starts with its shared folder; it "+why+".")
	}

	if resp.Diagnostics.HasError() {
		return
	}

	resource.ImportStatePassthroughWithIdentity(ctx, path.Root(attr), path.Root(attr), req, resp)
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

// refuseUnlessShareThere stops a write to a path that read as missing while its
// shared folder is unavailable: the path may still be there. action says what
// is not done to the path, such as "updated". It returns whether it added an
// error; when it did not, the path is missing.
func refuseUnlessShareThere(ctx context.Context, c *client.Client, p, action string, diags *diag.Diagnostics) bool {
	unavailable, err := shareUnavailable(ctx, c, p)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM shared folder", err)
		return true
	case unavailable:
		diags.AddError("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list shared folder %s, so %q cannot be %s. Retry once the shared folder is back, "+
				"or forget it with a removed block (lifecycle { destroy = false }).", dsmfilestation.ShareRoot(p), p, action))

		return true
	}

	return false
}

// refuseWhileUnavailable is refuseUnlessShareThere for a delete: forgetting
// the path would leave it unmanaged once the shared folder is back.
func refuseWhileUnavailable(ctx context.Context, c *client.Client, p string, diags *diag.Diagnostics) {
	refuseUnlessShareThere(ctx, c, p, "deleted or confirmed gone", diags)
}

func parentMissingDetail(p string) string {
	parent, _ := dsmfilestation.Split(p)

	return "Folder " + parent + " does not exist. Create it first, for example with a synology_filestation_folder resource that this one refers to, " +
		"or set create_parents = true to have DSM create it (folders created that way are not managed by Terraform)."
}

func existsDetail(p string, isDir bool) string {
	kind := "a file"
	if isDir {
		kind = "a folder"
	}

	return fmt.Sprintf("DSM already has %s at %q. The provider never adopts an existing file or folder; import it with an import block instead.", kind, p)
}

// refuseAnotherObject reports, and returns false for, an entry at a path
// state holds whose creation time is not the one state recorded: another
// object took the path since state last read it, as state that was not
// refreshed (terraform apply -refresh=false, or a tainted object's
// replacement on another NAS) shows. Such an object is never deleted.
func refuseAnotherObject(e dsmfilestation.Entry, recorded types.String, kind string, diags *diag.Diagnostics) bool {
	if !kit.Known(recorded) || e.CrTime == nil || unixTime(*e.CrTime) == recorded.ValueString() {
		return true
	}

	diags.AddError("Another "+kind+" is at the path",
		fmt.Sprintf("The %s at %q was created at %s, and state records %s: it is not the %s Terraform last read, so it is not deleted. "+
			"Plan with a refresh (not -refresh=false) to read what is there now, or forget the resource with a removed block "+
			"(lifecycle { destroy = false }).", kind, e.Path, unixTime(*e.CrTime), recorded.ValueString(), kind))

	return false
}

// sizeValue is the entry's size, or null.
func sizeValue(e dsmfilestation.Entry) types.Int64 {
	if e.Size == nil {
		return types.Int64Null()
	}

	return types.Int64Value(*e.Size)
}

// unixTime formats Unix seconds as RFC 3339 in UTC.
func unixTime(s int64) string {
	return time.Unix(s, 0).UTC().Format(time.RFC3339)
}

// timeValue is unixTime for a value DSM may not have reported.
func timeValue(s *int64) types.String {
	if s == nil {
		return types.StringNull()
	}

	return types.StringValue(unixTime(*s))
}

// plannedOrObserved returns an attribute's planned value, or the observed one when the
// plan has it unknown. An update returns what it planned for what DSM
// decides, such as a size or a time: without a refresh, the plan carries
// state's values, and a change made in DSM since is the next refresh's to
// record.
func plannedOrObserved[T interface{ IsUnknown() bool }](plan, observed T) T {
	if plan.IsUnknown() {
		return observed
	}

	return plan
}
