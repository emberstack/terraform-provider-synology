package container

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// composeMode is where a project's compose content comes from.
type composeMode int

const (
	modeContent composeMode = iota
	modeSpec
	modeFile
)

// modeOf reads the mode from a configuration, plan or state. A state with
// none set comes from an import, which is saved in content mode.
func modeOf(model containerProjectResourceModel) composeMode {
	switch {
	case !model.Spec.IsNull():
		return modeSpec
	case !model.ComposeFile.IsNull():
		return modeFile
	default:
		return modeContent
	}
}

// desired returns the compose content the plan asks for in content and spec
// modes, and false while it is unknown.
func desired(plan containerProjectResourceModel, diags *diag.Diagnostics) (string, bool) {
	switch modeOf(plan) {
	case modeSpec:
		text, known, err := renderSpec(plan.Spec)
		if err != nil {
			kit.AddAttributeError(diags, tfpath.Root("spec"), "Invalid spec", err)
		}

		return text, known && err == nil
	case modeContent:
		return plan.Content.ValueString(), kit.Known(plan.Content)
	default:
		return "", false
	}
}

// changes are what an update brings besides new content to build.
type changes struct {
	// triggers: rebuild_triggers changed.
	triggers bool
	// write: the provider writes the compose file. What runs may not be what
	// it wrote before, such as an edit someone built in Container Manager.
	write bool
	// failed: DSM shows the last build failed, which only a build clears.
	failed bool
}

// any reports changes after which the containers are not known to run the
// configuration: a running project needs a build, and for a stopped one
// built_content_sha256 goes null, so the next start builds.
func (ch changes) any() bool {
	return ch.triggers || ch.write || ch.failed
}

// projectView is what decideOp knows of a project, from state while planning
// and from DSM while applying.
type projectView struct {
	// built: the last build is of the content the project is to run.
	built bool
	// up: DSM shows the project running.
	up bool
	// live: containers may be running, whatever the status.
	live bool
	// hasContainers: there are containers to start. State does not say, so a
	// plan assumes them.
	hasContainers bool
}

// decideOp returns the operation that makes a project run, or not run, as the
// configuration says, or nil when there is nothing to do. ModifyPlan and
// Update both ask it, so what a plan announces is what the apply does.
func decideOp(running bool, view projectView, ch changes) *projectOp {
	switch {
	case !running && view.live:
		return stopOp
	case !running:
		return nil
	case ch.any() || !view.built || !view.hasContainers:
		return buildOp
	case !view.up:
		return startOp
	default:
		return nil
	}
}

func (r *containerProjectResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan containerProjectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// With compose_file, the folder is the file's; ValidateConfig made sure a
	// configured path agrees.
	if modeOf(plan) == modeFile {
		plan.Path = types.StringUnknown()
		if kit.Known(plan.ComposeFile) {
			plan.Path = types.StringValue(folderOf(plan.ComposeFile.ValueString()))
		}
	}

	// The hash of the content the plan asks for; unknown in file mode.
	desiredSum := types.StringUnknown()
	if content, ok := desired(plan, &resp.Diagnostics); ok {
		desiredSum = types.StringValue(sha256Hex(content))
	}

	if req.State.Raw.IsNull() {
		resp.Diagnostics.Append(resp.Plan.Set(ctx, planNew(plan, desiredSum))...)
		return
	}

	var state containerProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Unknown counts as a change, as the framework's RequiresReplace has it.
	if !plan.Path.Equal(state.Path) {
		resp.RequiresReplace = append(resp.RequiresReplace, tfpath.Root("path"))
	}

	// Content and spec projects whose compose file is gone cannot be
	// updated (DSM answers CodeUpdateFailed): a new project writes the file
	// again.
	if modeOf(plan) != modeFile && state.ContentSHA256.IsNull() {
		resp.RequiresReplace = append(resp.RequiresReplace, tfpath.Root("content_sha256"))
	}

	plan, acts := planChange(plan, state, desiredSum)

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Anything that reaches Update may change the status; in file mode it
	// may also see a compose file that changed after this plan, for
	// example one a synology_filestation_file rewrites in the same apply.
	if acts || !resp.Plan.Raw.Equal(req.State.Raw) {
		plan.Status = types.StringUnknown()

		if modeOf(plan) == modeFile {
			plan.ContentSHA256 = types.StringUnknown()
			plan.BuiltContentSHA256 = types.StringUnknown()
		}

		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	}
}

// planNew fills in the computed attributes of a project to create, whose
// content hashes to desiredSum.
func planNew(plan containerProjectResourceModel, desiredSum types.String) containerProjectResourceModel {
	plan.ID = types.StringUnknown()
	plan.Status = types.StringUnknown()
	plan.ContentSHA256 = desiredSum
	plan.WrittenContentSHA256 = desiredSum
	plan.BuiltContentSHA256 = types.StringNull()

	if modeOf(plan) == modeFile {
		plan.WrittenContentSHA256 = types.StringNull()
	}

	switch {
	case plan.Running.IsUnknown():
		plan.BuiltContentSHA256 = types.StringUnknown()
	case plan.Running.ValueBool():
		plan.BuiltContentSHA256 = desiredSum
	}

	return plan
}

// planChange fills in the computed attributes of a project in state, whose
// content is to hash to desiredSum, and reports whether the project is built,
// started or stopped, or may be.
func planChange(plan, state containerProjectResourceModel, desiredSum types.String) (containerProjectResourceModel, bool) {
	fileMode := modeOf(plan) == modeFile
	if fileMode {
		desiredSum = state.ContentSHA256
	}

	write := !fileMode && !desiredSum.Equal(state.ContentSHA256)

	plan.ID = state.ID
	plan.Status = state.Status
	plan.ContentSHA256 = desiredSum
	plan.BuiltContentSHA256 = state.BuiltContentSHA256

	// What the provider wrote changes only with a write. Update keeps to
	// this plan when it is known, so a file that changed after the plan is
	// never claimed as written.
	plan.WrittenContentSHA256 = state.WrittenContentSHA256

	switch {
	case fileMode:
		plan.WrittenContentSHA256 = types.StringNull()
	case write:
		plan.WrittenContentSHA256 = desiredSum
	}

	if plan.Running.IsUnknown() {
		plan.BuiltContentSHA256 = types.StringUnknown()
		return plan, true
	}

	status := state.Status.ValueString()
	ch := changes{
		triggers: !plan.RebuildTriggers.Equal(state.RebuildTriggers),
		write:    write,
		failed:   status == dsmcontainer.StatusBuildFailed,
	}

	op := decideOp(plan.Running.ValueBool(), projectView{
		built: desiredSum.Equal(state.BuiltContentSHA256),
		up:    upStatus(status),
		// A project whose build failed runs the last good build's containers
		// under BUILD_FAILED; the stop clears built_content_sha256, which is
		// what tells a stopped one from a running one here.
		live:          upStatus(status) || (ch.failed && kit.Known(state.BuiltContentSHA256)),
		hasContainers: true,
	}, ch)

	switch {
	case op == buildOp || op == startOp:
		plan.BuiltContentSHA256 = desiredSum
	case ch.any():
		plan.BuiltContentSHA256 = types.StringNull()
	}

	return plan, op != nil
}
