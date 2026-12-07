package container

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*containerProjectResource)(nil)
	_ resource.ResourceWithImportState    = (*containerProjectResource)(nil)
	_ resource.ResourceWithIdentity       = (*containerProjectResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*containerProjectResource)(nil)
	_ resource.ResourceWithValidateConfig = (*containerProjectResource)(nil)
)

// NewContainerProjectResource returns the synology_container_project resource.
func NewContainerProjectResource() resource.Resource {
	return &containerProjectResource{}
}

type containerProjectResource struct {
	data *kit.ProviderData
}

type containerProjectResourceModel struct {
	ID                 types.String   `tfsdk:"id"`
	Name               types.String   `tfsdk:"name"`
	Content            types.String   `tfsdk:"content"`
	Spec               types.Dynamic  `tfsdk:"spec"`
	ComposeFile        types.String   `tfsdk:"compose_file"`
	Path               types.String   `tfsdk:"path"`
	Running            types.Bool     `tfsdk:"running"`
	RebuildTriggers    types.Map      `tfsdk:"rebuild_triggers"`
	Status             types.String   `tfsdk:"status"`
	ContentSHA256      types.String   `tfsdk:"content_sha256"`
	BuiltContentSHA256 types.String   `tfsdk:"built_content_sha256"`
	WrittenSHA256      types.String   `tfsdk:"written_content_sha256"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

type containerProjectIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

// mode is where a project's compose content comes from.
type mode int

const (
	modeContent mode = iota
	modeSpec
	modeFile
)

// modeOf reads the mode from a configuration, plan or state. A state with
// none set comes from an import, which is saved in content mode.
func modeOf(m containerProjectResourceModel) mode {
	switch {
	case !m.Spec.IsNull():
		return modeSpec
	case !m.ComposeFile.IsNull():
		return modeFile
	default:
		return modeContent
	}
}

func (r *containerProjectResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_project"
}

func (r *containerProjectResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Container Manager project: a Docker Compose project in a folder of a shared folder (Container Manager > Project). " +
			"The compose file comes from exactly one of `content` (the file verbatim, so anything compose accepts, such as macvlan " +
			"networks, can be written), `spec` (an object the provider renders to YAML) or `compose_file` (an existing compose file, " +
			"which the provider never writes). Creating refuses a project that already exists (import it instead) and, with `content` " +
			"or `spec`, a folder that already holds a compose file. A content change rebuilds the project; DSM's own update does not. " +
			"A build that fails is an error showing the end of compose's output, as Container Manager's action log shows it: the only " +
			"diagnostic that carries text from DSM, and it can include what the project's own containers print. With `compose_file`, " +
			"whose content the provider keeps out of state, the output is not shown, because compose's errors can quote the file; the " +
			"error points to the action log instead. " +
			"Deleting removes the project, its containers and networks; the folder stays, and so does the compose file unless the " +
			"provider wrote it and it is unchanged. Projects a DSM package made are not changed or deleted.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id for the project, a UUID. The provider refuses to change or delete a project whose id differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Project name, as compose accepts it: lowercase letters, digits, `-` and `_`, starting with a letter or digit. " +
					"Changing it replaces the project.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"content": schema.StringAttribute{
				Description: "The compose file, verbatim, stored in state. Every refresh reads the file DSM holds, so an edit made outside " +
					"Terraform shows as a diff. Set one of `content`, `spec` and `compose_file`.",
				Optional: true,
			},
			"spec": schema.DynamicAttribute{
				Description: "The compose file as an object, such as `{ services = { app = { image = \"alpine:3.20\" } } }`, rendered to " +
					"YAML with sorted keys. An edit made outside Terraform shows as a change of `content_sha256`. Set one of `content`, " +
					"`spec` and `compose_file`.",
				Optional: true,
			},
			"compose_file": schema.StringAttribute{
				Description: "Path of an existing compose file, starting with its shared folder, such as `/docker/app/compose.yaml`. Its " +
					"name must be one DSM recognises: `compose.yaml`, `compose.yml`, `docker-compose.yml` or `docker-compose.yaml`, and it " +
					"must be the file DSM uses in that folder (DSM prefers them in that order), and UTF-8: creating the project makes DSM " +
					"write the file again as it read it, so a file that is not UTF-8 is refused. The provider never writes it, and keeps its " +
					"content out of state, so a compose file with secrets can be a `synology_filestation_file` with `content_wo`. When the " +
					"file changes, the next apply rebuilds the project; to rebuild in the same apply that changes it, put a hash of its " +
					"content, or its `content_wo_version`, in `rebuild_triggers`. Set one of `content`, `spec` and `compose_file`.",
				Optional: true,
			},
			"path": schema.StringAttribute{
				Description: "The project folder, starting with its shared folder, such as `/docker/app`. Required with `content` and " +
					"`spec`; with `compose_file`, it defaults to the file's folder and must match it. The folder must exist, for example as " +
					"a `synology_filestation_folder`. Changing it replaces the project.",
				Optional: true,
				Computed: true,
			},
			"running": schema.BoolAttribute{
				Description: "Whether the project runs. While true, the provider builds and starts the project after it is created, " +
					"after every change of the compose file or of `rebuild_triggers`, and while DSM shows its last build failed, and " +
					"starts it when DSM shows it stopped. While false, it is created without a build, and stopped, also when a failed " +
					"build left containers running; changes made meanwhile are built when it runs again. Defaults to true.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"rebuild_triggers": schema.MapAttribute{
				Description: "Arbitrary values; any change rebuilds the project, such as to pull a newer image under the same tag. " +
					"While `running` is false, the build waits until it runs again. When the build fails, state keeps the old values, so " +
					"the next apply tries again.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"status": schema.StringAttribute{
				Description: "DSM's status of the project: `CREATED`, `BUILDING`, `BUILD_FAILED`, `RUNNING`, `WARNING` (some containers " +
					"are down), `ERROR` or `STOPPED`.",
				Computed: true,
			},
			"content_sha256": schema.StringAttribute{
				Description: "SHA-256 of the compose content DSM holds, in hex; null while the compose file is missing.",
				Computed:    true,
			},
			"written_content_sha256": schema.StringAttribute{
				Description: "SHA-256 of the compose content the provider last wrote, in hex; null when it wrote none, as with " +
					"`compose_file` or after an import. Destroy deletes the compose file only while it still holds this content.",
				Computed: true,
			},
			"built_content_sha256": schema.StringAttribute{
				Description: "SHA-256 of the compose content the provider last built successfully, in hex. Null until it builds, and " +
					"while the project is stopped after a change that its containers do not run yet. When the project runs and " +
					"`content_sha256` differs from it, the next apply rebuilds.",
				Computed: true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Update: true, Delete: true, CreateDescription: "Bounds a create, " +
				"its build included. Defaults to 30m.", UpdateDescription: "Bounds an update, its build included. Defaults to 30m.",
				DeleteDescription: "Bounds a delete. Defaults to 10m."}),
		},
	}
}

func (r *containerProjectResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "Project name.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *containerProjectResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *containerProjectResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config containerProjectResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Name; known(v) && !dsmcontainer.ValidName(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Invalid project name",
			"Compose project names use lowercase letters, digits, \"-\" and \"_\", and start with a letter or digit.")
	}

	sources := 0
	for _, isSet := range []bool{!config.Content.IsNull(), !config.Spec.IsNull(), !config.ComposeFile.IsNull()} {
		if isSet {
			sources++
		}
	}

	if sources != 1 {
		resp.Diagnostics.AddAttributeError(tfpath.Root("content"), "Set one compose source",
			"Set exactly one of content (the compose file verbatim), spec (an object rendered to YAML) and compose_file (an existing compose file).")
	}

	if config.ComposeFile.IsNull() && config.Path.IsNull() {
		resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Missing project folder",
			"Set path to the project folder, such as /docker/app; the provider writes the compose file there.")
	}

	if v := config.Path; known(v) {
		if why := dsmfilestation.CheckPath(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	if v := config.ComposeFile; known(v) {
		file := v.ValueString()

		switch {
		case client.CheckNASPath(file) != "":
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Invalid compose_file", "compose_file "+client.CheckNASPath(file)+".")
		case !composeName(path.Base(file)):
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Not a compose file name",
				fmt.Sprintf("DSM recognises only %s as compose files.", strings.Join(dsmcontainer.ComposeFileNames, ", ")))
		case dsmfilestation.CheckPath(folderOf(file)) != "":
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Invalid compose_file",
				"The compose file's folder "+dsmfilestation.CheckPath(folderOf(file))+".")
		case known(config.Path) && config.Path.ValueString() != folderOf(file):
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "path does not match compose_file",
				fmt.Sprintf("The project folder is the compose file's folder, %s. Remove path, or set it to that folder.", folderOf(file)))
		}
	}

	if !config.Spec.IsNull() {
		if _, _, err := renderSpec(config.Spec); err != nil {
			resp.Diagnostics.AddAttributeError(tfpath.Root("spec"), "Invalid spec", err.Error()+".")
		}
	}
}

// desired returns the compose content the plan asks for in content and spec
// modes, and false while it is unknown.
func desired(m containerProjectResourceModel, diags *diag.Diagnostics) (string, bool) {
	switch modeOf(m) {
	case modeSpec:
		text, known, err := renderSpec(m.Spec)
		if err != nil {
			diags.AddAttributeError(tfpath.Root("spec"), "Invalid spec", err.Error()+".")
		}

		return text, known && err == nil
	case modeContent:
		return m.Content.ValueString(), known(m.Content)
	default:
		return "", false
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

	m := modeOf(plan)

	// With compose_file, the folder is the file's; ValidateConfig made sure a
	// configured path agrees.
	if m == modeFile {
		plan.Path = types.StringUnknown()
		if known(plan.ComposeFile) {
			plan.Path = types.StringValue(folderOf(plan.ComposeFile.ValueString()))
		}
	}

	content, contentKnown := desired(plan, &resp.Diagnostics)

	if req.State.Raw.IsNull() {
		plan.ID = types.StringUnknown()
		plan.Status = types.StringUnknown()
		plan.ContentSHA256 = types.StringUnknown()
		plan.BuiltContentSHA256 = types.StringNull()
		plan.WrittenSHA256 = types.StringNull()

		if contentKnown {
			plan.ContentSHA256 = types.StringValue(sum(content))
		}

		if m != modeFile {
			plan.WrittenSHA256 = plan.ContentSHA256
		}

		switch {
		case plan.Running.IsUnknown() || (plan.Running.ValueBool() && m == modeFile):
			plan.BuiltContentSHA256 = types.StringUnknown()
		case plan.Running.ValueBool():
			plan.BuiltContentSHA256 = plan.ContentSHA256
		}

		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)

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

	plan.ID = state.ID
	plan.Status = state.Status
	plan.ContentSHA256 = state.ContentSHA256
	plan.BuiltContentSHA256 = state.BuiltContentSHA256

	// Content and spec projects whose compose file is gone cannot be
	// updated (DSM answers CodeUpdateFailed): a new project writes the file
	// again.
	if m != modeFile && state.ContentSHA256.IsNull() {
		resp.RequiresReplace = append(resp.RequiresReplace, tfpath.Root("content_sha256"))
	}

	desiredSum := state.ContentSHA256
	switch {
	case m == modeFile:
	case contentKnown:
		desiredSum = types.StringValue(sum(content))
	default:
		desiredSum = types.StringUnknown()
	}

	plan.ContentSHA256 = desiredSum

	// What the provider wrote changes only with a write. Update keeps to
	// this plan when it is known, so a file that changed after the plan is
	// never claimed as written.
	plan.WrittenSHA256 = state.WrittenSHA256
	switch {
	case m == modeFile:
		plan.WrittenSHA256 = types.StringNull()
	case !desiredSum.Equal(state.ContentSHA256):
		plan.WrittenSHA256 = desiredSum
	}

	running, runningKnown := plan.Running.ValueBool(), !plan.Running.IsUnknown()
	status := state.Status.ValueString()
	ch := changes{
		triggers: !plan.RebuildTriggers.Equal(state.RebuildTriggers),
		write:    m != modeFile && !desiredSum.Equal(state.ContentSHA256),
		failed:   status == dsmcontainer.StatusBuildFailed,
	}

	var build, start, stop bool

	switch {
	case !runningKnown:
		build = true
	case running:
		build = desiredSum.IsUnknown() || !desiredSum.Equal(state.BuiltContentSHA256) || ch.rebuild()
		start = !build && !upStatus(status)
	default:
		// A project whose build failed runs the last good build's containers
		// under BUILD_FAILED; the stop clears built_content_sha256, which
		// is what tells a stopped one from a running one here.
		stop = upStatus(status) || (ch.failed && known(state.BuiltContentSHA256))
	}

	switch {
	case !runningKnown:
		plan.BuiltContentSHA256 = types.StringUnknown()
	case build || start:
		plan.BuiltContentSHA256 = desiredSum
	case ch.stale():
		plan.BuiltContentSHA256 = types.StringNull()
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Anything that reaches Update may change the status; in file mode it
	// may also see a compose file that changed after this plan, for
	// example one a synology_filestation_file rewrites in the same apply.
	if build || start || stop || !resp.Plan.Raw.Equal(req.State.Raw) {
		plan.Status = types.StringUnknown()

		if m == modeFile {
			plan.ContentSHA256 = types.StringUnknown()
			plan.BuiltContentSHA256 = types.StringUnknown()
		}

		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	}
}

func (r *containerProjectResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan containerProjectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Create(ctx, defaultCreateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	parent := ctx

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	name, folder, m := plan.Name.ValueString(), plan.Path.ValueString(), modeOf(plan)

	if _, exists, err := dsmcontainer.Find(ctx, c, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container projects before create", err)
		return
	} else if exists {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container project already exists",
			fmt.Sprintf("DSM already has a project named %q. The provider never adopts an existing project; import it with an import block instead.", name))
		return
	}

	info, err := dsmcontainer.ShareInfo(ctx, c, folder)
	if err != nil {
		if client.ErrorCode(err) == dsmcontainer.CodeNoLog {
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Shared folder is missing",
				fmt.Sprintf("DSM has no shared folder %s for the project folder %s.", dsmfilestation.ShareRoot(folder), folder))
			return
		}

		kit.AddError(&resp.Diagnostics, "Reading the project folder before create", err)

		return
	}

	content, _ := desired(plan, &resp.Diagnostics)

	switch {
	case m != modeFile && info.HasCompose:
		resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Folder already holds a compose file",
			fmt.Sprintf("Folder %s already holds %s. The provider never takes over a compose file it did not write: set compose_file = %q "+
				"to use it as it is, or import an existing project.", folder, info.ComposeName(), folder+"/"+info.ComposeName()))
		return
	case m == modeFile && !info.HasCompose:
		resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Compose file is missing",
			fmt.Sprintf("Folder %s holds no compose file; create %s first, for example with a synology_filestation_file resource.", folder, plan.ComposeFile.ValueString()))
		return
	case m == modeFile && info.ComposeName() != path.Base(plan.ComposeFile.ValueString()):
		resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "DSM uses another compose file", usesOtherDetail(folder, info, plan.ComposeFile.ValueString()))
		return
	case m == modeFile:
		// DSM's create writes the content it is sent to the file, so the
		// file is sent back as DSM read it, and only when that reading is
		// the file byte for byte.
		content = info.Content
		if !r.sameBytes(ctx, c, plan.ComposeFile.ValueString(), content, &resp.Diagnostics) {
			return
		}
	}

	if resp.Diagnostics.HasError() {
		return
	}

	created, err := dsmcontainer.Create(ctx, c, name, folder, content)
	if err != nil {
		switch code := client.ErrorCode(err); {
		case code == dsmcontainer.CodeNameTaken:
			resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container project already exists",
				fmt.Sprintf("A project named %q appeared in DSM while this one was being created. The provider never adopts an existing project; import it with an import block instead.", name))
		case code == dsmcontainer.CodeFolderTaken:
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Folder belongs to another project",
				fmt.Sprintf("Another Container Manager project uses folder %s; each project needs a folder of its own.", folder))
		case code == dsmcontainer.CodeFolderMissing:
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Project folder is missing",
				fmt.Sprintf("Folder %s does not exist. Create it first, for example with a synology_filestation_folder resource that this one refers to.", folder))
		case code == dsmcontainer.CodeInvalidName:
			resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "DSM refused the project name", fmt.Sprintf("DSM does not accept %q as a project name.", name))
		case client.OutcomeUnknown(err):
			// Read instead of sending the create again.
			if p, found, readErr := dsmcontainer.Find(ctx, c, name); readErr == nil && found && p.SharePath != nil && *p.SharePath == folder {
				plan.ContentSHA256, plan.BuiltContentSHA256 = types.StringUnknown(), types.StringNull()
				r.save(ctx, &resp.State, resp.Identity, plan, p, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, kind, name, false)
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM container project", err)
		default:
			kit.AddError(&resp.Diagnostics, "Creating DSM container project", err)
		}

		return
	}

	budget := r.data.Budget(readBackBudget)

	var stored dsmcontainer.Project
	converged, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		p, err := dsmcontainer.Get(ctx, c, created.ID)
		stored = p

		return err == nil && p.Content != nil && *p.Content == content, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, kind, name, err)
		return
	}

	if !converged {
		plan.ContentSHA256, plan.BuiltContentSHA256 = types.StringUnknown(), types.StringNull()
		r.save(ctx, &resp.State, resp.Identity, plan, stored, &resp.Diagnostics)
		kit.NotStored(&resp.Diagnostics, kind, "compose content", false)

		return
	}

	// Saved before the build, so a build that fails or outlasts the timeout
	// leaves the project in state, not on DSM alone.
	plan.BuiltContentSHA256 = types.StringNull()
	r.save(ctx, &resp.State, resp.Identity, plan, stored, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	if plan.Running.ValueBool() {
		result := runAction(ctx, c, r.budgets(), stored, buildAction, m != modeFile)
		r.report(&resp.Diagnostics, "", result)

		if result.Err == nil {
			plan.BuiltContentSHA256 = types.StringValue(sum(content))

			if result.Last.ID != "" {
				stored = result.Last
			}
		} else {
			kit.AddError(&resp.Diagnostics, "Building DSM container project", result.Err)
			resp.Diagnostics.AddError("Container project saved as tainted",
				fmt.Sprintf("Project %q was created, but its build failed. It is saved as tainted, and the next apply replaces it.", name))
		}
	}

	// The timeout may have run out during the build: the final read gets a
	// budget of its own.
	readCtx, readCancel := context.WithTimeout(parent, readBackBudget)
	defer readCancel()

	if resp.Diagnostics.HasError() {
		r.refresh(readCtx, &resp.State, resp.Identity, plan, stored.ID, &resp.Diagnostics)
		return
	}

	// The project was created and, when it runs, built: a read that fails
	// now is no reason to taint it, which would replace a healthy project and
	// delete its containers and images. State keeps what was read last, with
	// the build recorded; the next refresh reads the rest. DSM answering
	// without the project, or with another one under its name, is an error,
	// and the project is saved as tainted.
	var readDiags diag.Diagnostics

	unread := r.refresh(readCtx, &resp.State, resp.Identity, plan, stored.ID, &readDiags)

	if !readDiags.HasError() || !unread {
		resp.Diagnostics.Append(readDiags...)
		return
	}

	r.save(ctx, &resp.State, resp.Identity, plan, stored, &resp.Diagnostics)

	for _, d := range readDiags {
		resp.Diagnostics.AddWarning(d.Summary(), d.Detail()+" The project was created and, when it runs, built; the next plan reads it back.")
	}
}

func (r *containerProjectResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state containerProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	p, found, err := dsmcontainer.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container project", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, containerProjectIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	if replaced(state, p) {
		resp.Diagnostics.AddError("Container project was replaced outside Terraform", replacedDetail(state, p))
		return
	}

	// An import has only the name: it is saved in content mode, running as
	// DSM shows it, and what runs counts as built.
	if state.ID.IsNull() {
		state.Content = types.StringValue("")
		state.Running = types.BoolValue(up(p))
	}

	if modeOf(state) == modeFile && known(state.ComposeFile) && p.SharePath != nil {
		if info, err := dsmcontainer.ShareInfo(ctx, c, *p.SharePath); err == nil && info.HasCompose && info.ComposeName() != path.Base(state.ComposeFile.ValueString()) {
			resp.Diagnostics.AddWarning("DSM uses another compose file", usesOtherDetail(*p.SharePath, info, state.ComposeFile.ValueString()))
		}
	}

	r.observe(ctx, c, &resp.State, resp.Identity, state, p, &resp.Diagnostics)
}

func (r *containerProjectResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state containerProjectResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Update(ctx, defaultUpdateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name, m := state.Name.ValueString(), modeOf(plan)
	budget := r.data.Budget(readBackBudget)

	p, ok := r.current(ctx, c, state, "update", &resp.Diagnostics)
	if !ok {
		return
	}

	p, err := waitIdle(ctx, c, r.data.Budget(buildingBudget), p)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Waiting for DSM container project", err)
		return
	}

	current, err := dsmcontainer.Get(ctx, c, p.ID)
	if err != nil {
		if client.ErrorCode(err) == dsmcontainer.CodeComposeMissing {
			resp.Diagnostics.AddError("Compose file is missing", missingDetail(name, state.Path.ValueString(), m, plan.ComposeFile.ValueString()))
			return
		}

		kit.AddError(&resp.Diagnostics, "Reading DSM container project before update", err)

		return
	}

	wrote := false

	if m == modeFile {
		info, err := dsmcontainer.ShareInfo(ctx, c, state.Path.ValueString())
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading the project folder before update", err)
			return
		}

		if info.ComposeName() != path.Base(plan.ComposeFile.ValueString()) {
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "DSM uses another compose file", usesOtherDetail(state.Path.ValueString(), info, plan.ComposeFile.ValueString()))
			return
		}

		// The file is the configuration's now, not the provider's.
		plan.WrittenSHA256 = types.StringNull()
	} else {
		content, _ := desired(plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}

		wrote = *current.Content != content
		if wrote {
			ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
				Summary: "Updating DSM container project",
				Err:     dsmcontainer.Update(ctx, c, p.ID, content),
				Budget:  budget,
				Done: func(ctx context.Context) (bool, error) {
					q, err := dsmcontainer.Get(ctx, c, p.ID)
					if err == nil {
						current = q
					}

					return err == nil && *q.Content == content, err
				},
				NotStored: fmt.Sprintf("Project %q's compose file reads back differently from the configuration.", name),
			})
			if !ok {
				return
			}
		}

		if plan.WrittenSHA256.IsUnknown() {
			plan.WrittenSHA256 = state.WrittenSHA256
			if wrote {
				plan.WrittenSHA256 = types.StringValue(sum(content))
			}
		}
	}

	// From here on, current is DSM's project after the write: its status,
	// containers and updated_at, which tells a lost build reply apart.
	builtNow := sum(*current.Content)
	built := state.BuiltContentSHA256
	ch := changes{
		triggers: !plan.RebuildTriggers.Equal(state.RebuildTriggers),
		write:    wrote,
		failed:   current.StatusIs(dsmcontainer.StatusBuildFailed),
	}

	switch {
	case !plan.Running.ValueBool():
		stopped := true

		if live(current) {
			result := runAction(ctx, c, r.budgets(), current, stopAction, m != modeFile)
			r.report(&resp.Diagnostics, "Stopping", result)
			stopped = result.Err == nil
		}

		switch {
		case !stopped:
			// The containers may still run the last build: state keeps
			// what it knew, so the next plan stops them again, and the old
			// triggers, so a rebuild they ask for stays pending.
			built = state.BuiltContentSHA256
			plan.RebuildTriggers = state.RebuildTriggers
		case !plan.BuiltContentSHA256.IsUnknown():
			built = plan.BuiltContentSHA256
		case ch.stale():
			built = types.StringNull()
		}
	case ch.rebuild() || !built.Equal(types.StringValue(builtNow)) || len(current.ContainerIDs) == 0:
		result := runAction(ctx, c, r.budgets(), current, buildAction, m != modeFile)
		r.report(&resp.Diagnostics, "Building", result)

		if result.Err == nil {
			built = types.StringValue(builtNow)
		} else {
			// The apply fails, so state may differ from the plan: keeping
			// the old triggers leaves the rebuild they ask for pending.
			plan.RebuildTriggers = state.RebuildTriggers
		}
	case !up(current):
		r.report(&resp.Diagnostics, "Starting", runAction(ctx, c, r.budgets(), current, startAction, m != modeFile))
	}

	plan.BuiltContentSHA256 = built
	r.refresh(ctx, &resp.State, resp.Identity, plan, p.ID, &resp.Diagnostics)
}

func (r *containerProjectResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state containerProjectResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := state.Timeouts.Delete(ctx, defaultDeleteTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	name := state.Name.ValueString()
	budget := r.data.Budget(readBackBudget)

	p, found, err := dsmcontainer.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container project before delete", err)
		return
	}

	if found {
		if replaced(state, p) || state.ID.IsNull() {
			resp.Diagnostics.AddError("Container project was replaced outside Terraform", replacedDetail(state, p))
			return
		}

		if p.Package() {
			resp.Diagnostics.AddError("Container project belongs to a package", packageDetail(name))
			return
		}

		if p, err = waitIdle(ctx, c, r.data.Budget(buildingBudget), p); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM container project", err)
			return
		}

		// DSM stops a running project's containers itself.
		ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
			Summary: "Deleting DSM container project",
			Err:     dsmcontainer.Delete(ctx, c, p.ID),
			Budget:  budget,
			Done: func(ctx context.Context) (bool, error) {
				_, found, err := dsmcontainer.Find(ctx, c, name)
				return !found, err
			},
			AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmcontainer.CodeNotFound },
			NotStored:   fmt.Sprintf("Project %q is still listed.", name),
		})
		if !ok {
			return
		}
	}

	if known(state.WrittenSHA256) && modeOf(state) != modeFile {
		r.removeComposeFile(ctx, c, state.Path.ValueString(), state.WrittenSHA256.ValueString(), &resp.Diagnostics)
	}
}

// sameBytes reports whether the compose file holds exactly content, DSM's
// reading of it, which a file-mode create sends back and DSM writes to the
// file. DSM reads the file as UTF-8 and replaces bytes that are not, so
// sending such a file back would rewrite it.
func (r *containerProjectResource) sameBytes(ctx context.Context, c *client.Client, file, content string, diags *diag.Diagnostics) bool {
	raw, err := dsmfilestation.Download(ctx, c, file)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading the compose file before create", err)
	case !utf8.Valid(raw):
		diags.AddAttributeError(tfpath.Root("compose_file"), "Compose file is not UTF-8",
			fmt.Sprintf("%s holds bytes that are not UTF-8. Creating the project makes DSM write the file again as it read it, with "+
				"those bytes replaced, and the provider never changes this file. Save it as UTF-8, then apply again.", file))
	case string(raw) != content:
		diags.AddAttributeError(tfpath.Root("compose_file"), "Compose file changed while it was read",
			fmt.Sprintf("%s changed between two reads. Creating the project makes DSM write the file again as it read it, so the "+
				"provider does not create it while the file changes. Apply again once nothing writes to it.", file))
	default:
		return true
	}

	return false
}

// removeComposeFile deletes the compose file the provider wrote, but only
// while it holds what the provider wrote last and no project uses its folder,
// such as one created there after this one was deleted outside Terraform.
func (r *containerProjectResource) removeComposeFile(ctx context.Context, c *client.Client, folder, written string, diags *diag.Diagnostics) {
	projects, err := dsmcontainer.List(ctx, c)
	if err != nil {
		kit.AddWarning(diags, "Compose file left in place", err)
		return
	}

	for _, p := range projects {
		if p.SharePath != nil && *p.SharePath == folder {
			diags.AddWarning("Compose file left in place",
				fmt.Sprintf("Project %q uses folder %s now, so its compose file is not deleted.", p.Name, folder))

			return
		}
	}

	info, err := dsmcontainer.ShareInfo(ctx, c, folder)

	switch {
	case client.ErrorCode(err) == dsmcontainer.CodeNoLog:
		return
	case err != nil:
		kit.AddWarning(diags, "Compose file left in place", err)
		return
	case !info.HasCompose:
		return
	case sum(info.Content) != written:
		diags.AddWarning("Compose file left in place",
			fmt.Sprintf("%s/%s changed since the provider wrote it, so it is not deleted.", folder, info.ComposeName()))
		return
	}

	file := folder + "/" + info.ComposeName()

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Deleting the project's compose file",
		Err:     dsmfilestation.Delete(ctx, c, file),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmfilestation.Stat(ctx, c, file)
			return !found, err
		},
		NotStored: fmt.Sprintf("File %q is still there.", file),
	})
}

func (r *containerProjectResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, tfpath.Root("name"), tfpath.Root("name"), req, resp)
}

// current reads the project before a write and refuses one that is gone,
// replaced, or a package's.
func (r *containerProjectResource) current(ctx context.Context, c *client.Client, state containerProjectResourceModel, op string, diags *diag.Diagnostics) (dsmcontainer.Project, bool) {
	name := state.Name.ValueString()

	p, found, err := dsmcontainer.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM container project before "+op, err)
	case !found:
		diags.AddError("Container project is missing on DSM", fmt.Sprintf("DSM no longer lists project %q. Refresh to see what Terraform plans next.", name))
	case replaced(state, p):
		diags.AddError("Container project was replaced outside Terraform", replacedDetail(state, p))
	case p.Package():
		diags.AddError("Container project belongs to a package", packageDetail(name))
	default:
		return p, true
	}

	return p, false
}

// budgets are the waits of an action whose reply was lost, and of the status
// after one DSM answered.
func (r *containerProjectResource) budgets() [2]time.Duration {
	return [2]time.Duration{r.data.Budget(buildingBudget), r.data.Budget(readBackBudget)}
}

// report adds an action's outcome to diags; an error only when verb is set,
// for callers that report it themselves.
func (r *containerProjectResource) report(diags *diag.Diagnostics, verb string, result actionResult) {
	if result.Warning != nil {
		kit.AddWarning(diags, "DSM reported an error, but the action took effect", result.Warning)
	}

	if result.Unshown != "" {
		// Unshown is one of DSM's known statuses, or "an unknown status".
		diags.AddWarning("Container project is not running",
			fmt.Sprintf("Compose finished without an error, but DSM reports the project %s: some containers may have exited. "+
				"See Container Manager > Project.", result.Unshown))
	}

	if result.Err != nil && verb != "" {
		kit.AddError(diags, verb+" DSM container project", result.Err)
	}
}

// refresh reads the project after a write and saves it with m's
// configuration. It reports whether a read failed, as opposed to DSM
// answering without the project or with another one under its name.
func (r *containerProjectResource) refresh(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerProjectResourceModel, id string, diags *diag.Diagnostics) (unread bool) {
	p, found, err := dsmcontainer.Find(ctx, r.data.Client, m.Name.ValueString())

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM container project after the change", err)
		return true
	case !found:
		kit.AddError(diags, "Reading DSM container project after the change", kit.Problemf("DSM no longer lists %s %q", kind, m.Name.ValueString()))
		return false
	case p.ID != id:
		kit.AddError(diags, "Reading DSM container project after the change",
			kit.Problemf("DSM lists %s %q under another id: it was replaced outside Terraform", kind, m.Name.ValueString()))
		return false
	}

	m.ID = types.StringValue(p.ID)

	return r.observe(ctx, r.data.Client, state, identity, m, p, diags)
}

// observe saves p with m's configuration, reading its compose content. It
// reports whether that read failed.
func (r *containerProjectResource) observe(ctx context.Context, c *client.Client, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerProjectResourceModel, p dsmcontainer.Project, diags *diag.Diagnostics) (unread bool) {
	full, err := dsmcontainer.Get(ctx, c, p.ID)

	switch {
	case client.ErrorCode(err) == dsmcontainer.CodeComposeMissing:
		m.ContentSHA256 = types.StringNull()

		if modeOf(m) == modeContent {
			m.Content = types.StringNull()
		}

		diags.AddWarning("Compose file is missing", missingDetail(p.Name, dsmStr(p.SharePath), modeOf(m), m.ComposeFile.ValueString()))
	case err != nil:
		kit.AddError(diags, "Reading DSM container project", err)
		return true
	default:
		m.ContentSHA256 = types.StringValue(sum(*full.Content))

		if modeOf(m) == modeContent {
			m.Content = types.StringValue(*full.Content)
		}

		p.Status = full.Status
	}

	if m.BuiltContentSHA256.IsNull() && up(p) && !m.ContentSHA256.IsNull() && m.ID.IsNull() {
		m.BuiltContentSHA256 = m.ContentSHA256
	}

	r.save(ctx, state, identity, m, p, diags)

	return false
}

// save writes p to state and identity with m's configuration and hashes.
func (r *containerProjectResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerProjectResourceModel, p dsmcontainer.Project, diags *diag.Diagnostics) {
	m.ID = types.StringValue(p.ID)
	m.Name = types.StringValue(p.Name)
	m.Path = types.StringPointerValue(p.SharePath)
	m.Status = types.StringPointerValue(p.Status)

	if m.ContentSHA256.IsUnknown() {
		m.ContentSHA256 = types.StringNull()

		if p.Content != nil {
			m.ContentSHA256 = types.StringValue(sum(*p.Content))
		}
	}

	if m.BuiltContentSHA256.IsUnknown() {
		m.BuiltContentSHA256 = types.StringNull()
	}

	if m.WrittenSHA256.IsUnknown() {
		m.WrittenSHA256 = types.StringNull()
	}

	if m.Running.IsUnknown() || m.Running.IsNull() {
		m.Running = types.BoolValue(up(p))
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, containerProjectIdentityModel{Name: types.StringValue(p.Name)})...)
	}
}

func dsmStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func known(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// replaced reports whether DSM's project carries a different id from the one
// in state: same name, different project.
func replaced(state containerProjectResourceModel, p dsmcontainer.Project) bool {
	return known(state.ID) && p.ID != state.ID.ValueString()
}

func replacedDetail(state containerProjectResourceModel, p dsmcontainer.Project) string {
	inState := state.ID.ValueString()
	if !known(state.ID) {
		inState = "none"
	}

	return kit.ReplacedDetail(kind, state.Name.ValueString(), "id", p.ID, inState)
}

func packageDetail(name string) string {
	return fmt.Sprintf("DSM marks project %q as made by a package, which manages it; the provider does not change or delete it. "+
		"Remove it from Terraform with a removed block (lifecycle { destroy = false }).", name)
}

func usesOtherDetail(folder string, info dsmcontainer.Folder, configured string) string {
	return fmt.Sprintf("DSM uses %s in folder %s, not %s: it prefers %s, in that order. Point compose_file at %s, or remove the other file.",
		info.ComposeName(), folder, path.Base(configured), strings.Join(dsmcontainer.ComposeFileNames, ", "), folder+"/"+info.ComposeName())
}

// missingDetail explains a project whose compose file is gone.
func missingDetail(name, folder string, m mode, composeFile string) string {
	if m == modeFile {
		return fmt.Sprintf("Project %q has no compose file in %s, so every build fails. Restore %s; the provider never writes it.", name, folder, composeFile)
	}

	return fmt.Sprintf("Project %q has no compose file in %s. The next plan replaces the project, which writes the file again.", name, folder)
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

// rebuild reports, for a running project, changes that need a build.
func (ch changes) rebuild() bool {
	return ch.triggers || ch.write || ch.failed
}

// stale reports, for a stopped project, changes after which the containers
// are not known to run the configuration: built_content_sha256 goes null, so
// the next start builds.
func (ch changes) stale() bool {
	return ch.triggers || ch.write || ch.failed
}
