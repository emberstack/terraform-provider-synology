package container

import (
	"context"
	"fmt"
	"path"
	"strings"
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
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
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
	ID                   types.String   `tfsdk:"id"`
	Name                 types.String   `tfsdk:"name"`
	Content              types.String   `tfsdk:"content"`
	Spec                 types.Dynamic  `tfsdk:"spec"`
	ComposeFile          types.String   `tfsdk:"compose_file"`
	Path                 types.String   `tfsdk:"path"`
	Running              types.Bool     `tfsdk:"running"`
	RebuildTriggers      types.Map      `tfsdk:"rebuild_triggers"`
	Status               types.String   `tfsdk:"status"`
	ContentSHA256        types.String   `tfsdk:"content_sha256"`
	BuiltContentSHA256   types.String   `tfsdk:"built_content_sha256"`
	WrittenContentSHA256 types.String   `tfsdk:"written_content_sha256"`
	Timeouts             timeouts.Value `tfsdk:"timeouts"`
}

type containerProjectIdentityModel struct {
	Name types.String `tfsdk:"name"`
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
			"or `spec`, a folder whose compose file holds anything else; a file that already holds exactly the configured content " +
			"counts as written by the provider. A content change rebuilds the project; DSM's own update does not. " +
			"A build that fails is an error showing the end of compose's output, as Container Manager's action log shows it: the only " +
			"diagnostic that carries text from DSM, and it can include what the project's own containers print. With `compose_file`, " +
			"whose content the provider keeps out of state, the output is not shown, because compose's errors can quote the file; the " +
			"error points to the action log instead. " +
			"Deleting removes the project, its containers and networks; the folder stays, and so does the compose file unless the " +
			"provider wrote it and it is unchanged.",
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
					"content out of state, so a compose file with secrets can be a `synology_filestation_file` with `content_wo`. An import " +
					"is the exception: it saves the file as `content`, so state holds it and the first plan shows it, until the next " +
					"apply. When the file changes, the next apply rebuilds the project; to rebuild in the same apply that changes it, " +
					"put a hash of its content, or its `content_wo_version`, in `rebuild_triggers`. Set one of `content`, `spec` and " +
					"`compose_file`.",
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
				Description: "SHA-256 of the compose content the provider last wrote, or found already in place when it created the " +
					"project, in hex; null when it wrote none, as with `compose_file` or after an import. Destroy deletes " +
					"the compose file only while it still holds this content.",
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

	if v := config.Name; kit.Known(v) && !dsmcontainer.ValidName(v.ValueString()) {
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

	if v := config.Path; kit.Known(v) {
		if why := client.CheckNASPath(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	if v := config.ComposeFile; kit.Known(v) {
		file := v.ValueString()

		switch {
		case client.CheckNASPath(file) != "":
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Invalid compose_file", "compose_file "+client.CheckNASPath(file)+".")
		case !composeName(path.Base(file)):
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Not a compose file name",
				fmt.Sprintf("DSM recognises only %s as compose files.", strings.Join(dsmcontainer.ComposeFileNames, ", ")))
		case client.CheckNASPath(folderOf(file)) != "":
			resp.Diagnostics.AddAttributeError(tfpath.Root("compose_file"), "Invalid compose_file",
				"The compose file's folder "+client.CheckNASPath(folderOf(file))+".")
		case kit.Known(config.Path) && config.Path.ValueString() != folderOf(file):
			resp.Diagnostics.AddAttributeError(tfpath.Root("path"), "path does not match compose_file",
				fmt.Sprintf("The project folder is the compose file's folder, %s. Remove path, or set it to that folder.", folderOf(file)))
		}
	}

	if !config.Spec.IsNull() {
		if _, _, err := renderSpec(config.Spec); err != nil {
			kit.AddAttributeError(&resp.Diagnostics, tfpath.Root("spec"), "Invalid spec", err)
		}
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

	content, ok := r.checkCreate(ctx, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	// Unknown in a plan whose content was not known yet.
	if modeOf(plan) != modeFile {
		plan.WrittenContentSHA256 = types.StringValue(sha256Hex(content))
	}

	out := projectTarget{state: &resp.State, identity: resp.Identity}

	stored, ok := r.createProject(ctx, out, plan, content, &resp.Diagnostics)
	if !ok {
		return
	}

	// Saved before the build, so a build that fails or outlasts the timeout
	// leaves the project in state, not on DSM alone.
	plan.BuiltContentSHA256 = types.StringNull()
	out.save(ctx, plan, stored, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	if plan.Running.ValueBool() {
		result := runProjectOp(ctx, r.data.Client, r.opOptions(modeOf(plan)), stored, buildOp)
		warnOpResult(&resp.Diagnostics, result)

		if result.Err == nil {
			plan.BuiltContentSHA256 = types.StringValue(sha256Hex(content))

			if result.Last.ID != "" {
				stored = result.Last
			}
		} else {
			kit.AddError(&resp.Diagnostics, "Building DSM container project", result.Err)
			resp.Diagnostics.AddError("Container project saved as tainted",
				fmt.Sprintf("Project %q was created, but its build failed. It is saved as tainted, and the next apply replaces it.", plan.Name.ValueString()))
		}
	}

	// The timeout may have run out during the build: the final read gets a
	// budget of its own.
	readCtx, readCancel := context.WithTimeout(parent, readBackBudget)
	defer readCancel()

	if resp.Diagnostics.HasError() {
		r.refresh(readCtx, out, plan, stored.ID, &resp.Diagnostics)
		return
	}

	r.finishCreate(readCtx, out, plan, stored, &resp.Diagnostics)
}

// checkCreate refuses a create that would take over a project or a compose
// file, or that DSM cannot do, and returns the compose content to send.
func (r *containerProjectResource) checkCreate(ctx context.Context, plan containerProjectResourceModel, diags *diag.Diagnostics) (string, bool) {
	c := r.data.Client
	name, folder, file := plan.Name.ValueString(), plan.Path.ValueString(), plan.ComposeFile.ValueString()

	if _, exists, err := dsmcontainer.Find(ctx, c, name); err != nil {
		kit.AddError(diags, "Reading DSM container projects before create", err)
		return "", false
	} else if exists {
		diags.AddAttributeError(tfpath.Root("name"), "Container project already exists",
			fmt.Sprintf("DSM already has a project named %q. The provider never adopts an existing project; import it with an import block instead.", name))
		return "", false
	}

	info, err := dsmcontainer.ShareInfo(ctx, c, folder)
	if err != nil {
		if client.ErrorCode(err) == dsmcontainer.CodeShareMissing {
			diags.AddAttributeError(tfpath.Root("path"), "Shared folder is missing",
				fmt.Sprintf("DSM has no shared folder %s for the project folder %s.", dsmfilestation.ShareRoot(folder), folder))
			return "", false
		}

		kit.AddError(diags, "Reading the project folder before create", err)

		return "", false
	}

	if modeOf(plan) != modeFile {
		content, _ := desired(plan, diags)
		if diags.HasError() {
			return "", false
		}

		// A file that already holds the content, such as the one a project
		// deleted outside Terraform left, stays as it is when DSM writes it.
		if info.HasCompose && info.Content != content {
			diags.AddAttributeError(tfpath.Root("path"), "Folder already holds a compose file",
				fmt.Sprintf("Folder %s already holds %s, with other content than the configuration. The provider never takes over a compose "+
					"file it did not write: set compose_file = %q to use it as it is, or import an existing project.",
					folder, info.ComposeName(), folder+"/"+info.ComposeName()))
			return "", false
		}

		return content, true
	}

	switch {
	case !info.HasCompose:
		diags.AddAttributeError(tfpath.Root("compose_file"), "Compose file is missing",
			fmt.Sprintf("Folder %s holds no compose file; create %s first, for example with a synology_filestation_file resource.", folder, file))
		return "", false
	case info.ComposeName() != path.Base(file):
		diags.AddAttributeError(tfpath.Root("compose_file"), "DSM uses another compose file", usesOtherDetail(folder, info, file))
		return "", false
	}

	// DSM's create writes the content it is sent to the file, so the file is
	// sent back as DSM read it, and only when that reading is the file byte
	// for byte.
	return info.Content, r.sameBytes(ctx, c, file, info.Content, diags)
}

// createProject sends the create and reads the project back until it shows
// content. A project DSM made, but whose content cannot be confirmed, is saved
// with an error, which Terraform records as tainted; the next apply replaces
// it.
func (r *containerProjectResource) createProject(ctx context.Context, out projectTarget, plan containerProjectResourceModel, content string, diags *diag.Diagnostics) (dsmcontainer.Project, bool) {
	c := r.data.Client
	name, folder := plan.Name.ValueString(), plan.Path.ValueString()

	// What an unconfirmed project is saved with: DSM's content, unbuilt.
	unconfirmed := plan
	unconfirmed.ContentSHA256, unconfirmed.BuiltContentSHA256 = types.StringUnknown(), types.StringNull()

	created, err := dsmcontainer.Create(ctx, c, name, folder, content)
	if err != nil {
		if !client.OutcomeUnknown(err) {
			addCreateError(diags, name, folder, err)
			return dsmcontainer.Project{}, false
		}

		// Read instead of sending the create again.
		if p, found, readErr := dsmcontainer.Find(ctx, c, name); readErr == nil && found && p.SharePath != nil && *p.SharePath == folder {
			out.save(ctx, unconfirmed, p, diags)
			kit.LostReply(diags, kind, name, false)
		}

		kit.AddError(diags, "Creating DSM container project", err)

		return dsmcontainer.Project{}, false
	}

	var stored dsmcontainer.Project

	converged, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		p, err := dsmcontainer.Get(ctx, c, created.ID)
		stored = p

		return err == nil && p.Content != nil && *p.Content == content, err
	})

	switch {
	case err != nil:
		// The create's own reply has what state needs. An import, the way out
		// when nothing is saved, would lose the record that the provider
		// wrote the compose file.
		out.save(ctx, unconfirmed, created, diags)
		kit.AddError(diags, "Reading DSM container project after create", err)
		diags.AddError("Container project saved as tainted",
			fmt.Sprintf("DSM acknowledged creating project %q, but it could not be read back. It is saved as tainted, and the next apply "+
				"replaces it. Run terraform untaint to keep it.", name))

		return dsmcontainer.Project{}, false
	case !converged:
		out.save(ctx, unconfirmed, stored, diags)
		kit.NotStored(diags, kind, "compose content", false)

		return dsmcontainer.Project{}, false
	}

	return stored, true
}

// addCreateError reports a create DSM refused.
func addCreateError(diags *diag.Diagnostics, name, folder string, err error) {
	switch client.ErrorCode(err) {
	case dsmcontainer.CodeNameTaken:
		diags.AddAttributeError(tfpath.Root("name"), "Container project already exists",
			fmt.Sprintf("A project named %q appeared in DSM while this one was being created. The provider never adopts an existing project; import it with an import block instead.", name))
	case dsmcontainer.CodeFolderTaken:
		diags.AddAttributeError(tfpath.Root("path"), "Folder belongs to another project",
			fmt.Sprintf("Another Container Manager project uses folder %s; each project needs a folder of its own.", folder))
	case dsmcontainer.CodeFolderMissing:
		diags.AddAttributeError(tfpath.Root("path"), "Project folder is missing",
			fmt.Sprintf("Folder %s does not exist. Create it first, for example with a synology_filestation_folder resource that this one refers to.", folder))
	case dsmcontainer.CodeInvalidName:
		diags.AddAttributeError(tfpath.Root("name"), "DSM refused the project name", fmt.Sprintf("DSM does not accept %q as a project name.", name))
	default:
		kit.AddError(diags, "Creating DSM container project", err)
	}
}

// finishCreate reads a project that was created and, when it runs, built. A
// read that fails now is no reason to taint it, which would replace a healthy
// project and delete its containers and images: state keeps stored, what was
// read last, and the error is a warning; the next refresh reads the rest. DSM
// answering without the project, or with another one under its name, is an
// error, and the project is saved as tainted.
func (r *containerProjectResource) finishCreate(ctx context.Context, out projectTarget, plan containerProjectResourceModel, stored dsmcontainer.Project, diags *diag.Diagnostics) {
	var readDiags diag.Diagnostics

	unread := r.refresh(ctx, out, plan, stored.ID, &readDiags)

	if !readDiags.HasError() || !unread {
		diags.Append(readDiags...)
		return
	}

	out.save(ctx, plan, stored, diags)

	for _, d := range readDiags {
		diags.AddWarning(d.Summary(), d.Detail()+" The project was created and, when it runs, built; the next plan reads it back.")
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

	if modeOf(state) == modeFile && kit.Known(state.ComposeFile) && p.SharePath != nil {
		if info, err := dsmcontainer.ShareInfo(ctx, c, *p.SharePath); err == nil && info.HasCompose && info.ComposeName() != path.Base(state.ComposeFile.ValueString()) {
			resp.Diagnostics.AddWarning("DSM uses another compose file", usesOtherDetail(*p.SharePath, info, state.ComposeFile.ValueString()))
		}
	}

	r.observe(ctx, projectTarget{state: &resp.State, identity: resp.Identity}, state, p, &resp.Diagnostics)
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

	parent := ctx

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	out := projectTarget{state: &resp.State, identity: resp.Identity}

	current, ok := r.readForUpdate(ctx, plan, state, &resp.Diagnostics)
	if !ok {
		return
	}

	wrote := false

	if modeOf(plan) == modeFile {
		if !r.checkComposeFile(ctx, plan, state, &resp.Diagnostics) {
			return
		}

		// The file is the configuration's now, not the provider's.
		plan.WrittenContentSHA256 = types.StringNull()
	} else {
		content, _ := desired(plan, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}

		wrote = *current.Content != content
		if wrote {
			if current, ok = r.writeContent(ctx, out, state, current, content, &resp.Diagnostics); !ok {
				return
			}
		}

		if plan.WrittenContentSHA256.IsUnknown() {
			plan.WrittenContentSHA256 = state.WrittenContentSHA256
			if wrote {
				plan.WrittenContentSHA256 = types.StringValue(sha256Hex(content))
			}
		}
	}

	// From here on, current is DSM's project after the write: its status,
	// containers and updated_at, which tells a lost build reply apart.
	content := types.StringValue(sha256Hex(*current.Content))
	plan.ContentSHA256 = content
	ch := changes{
		triggers: !plan.RebuildTriggers.Equal(state.RebuildTriggers),
		write:    wrote,
		failed:   current.StatusIs(dsmcontainer.StatusBuildFailed),
	}

	// Saved before compose runs, with the build and the triggers still
	// pending, so an operation that fails or outlasts the timeout leaves the
	// write on record: destroy deletes only the file it knows as written.
	pending := plan
	pending.BuiltContentSHA256, pending.RebuildTriggers = state.BuiltContentSHA256, state.RebuildTriggers
	out.save(ctx, pending, current, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	op := decideOp(plan.Running.ValueBool(), projectView{
		built:         state.BuiltContentSHA256.Equal(content),
		up:            up(current),
		live:          live(current),
		hasContainers: len(current.ContainerIDs) > 0,
	}, ch)

	var result opResult

	if op != nil {
		result = runProjectOp(ctx, c, r.opOptions(modeOf(plan)), current, op)
		warnOpResult(&resp.Diagnostics, result)
	}

	if result.Err != nil {
		kit.AddError(&resp.Diagnostics, op.doing+" DSM container project", result.Err)
	}

	built := state.BuiltContentSHA256

	switch {
	case result.Err != nil:
		// The apply fails, so state may differ from the plan. The old hash
		// makes the next plan build, or stop containers that may still run,
		// again, and the old triggers leave the rebuild they ask for pending.
		plan.RebuildTriggers = state.RebuildTriggers
	case op == buildOp:
		built = content
	case plan.Running.ValueBool():
	case !plan.BuiltContentSHA256.IsUnknown():
		built = plan.BuiltContentSHA256
	case ch.any():
		built = types.StringNull()
	}

	plan.BuiltContentSHA256 = built

	if result.Last.ID != "" {
		current = result.Last
	}

	// Saved once more before the final read, which may fail, and which gets a
	// budget of its own: the timeout may have run out during the build.
	out.save(ctx, plan, current, &resp.Diagnostics)

	readCtx, readCancel := context.WithTimeout(parent, readBackBudget)
	defer readCancel()

	r.refresh(readCtx, out, plan, current.ID, &resp.Diagnostics)
}

// readForUpdate returns the project in state as get shows it, once DSM is not
// building it, and refuses one that is gone, replaced, or without its compose
// file.
func (r *containerProjectResource) readForUpdate(ctx context.Context, plan, state containerProjectResourceModel, diags *diag.Diagnostics) (dsmcontainer.Project, bool) {
	c := r.data.Client
	name := state.Name.ValueString()

	p, found, err := dsmcontainer.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM container project before update", err)
		return p, false
	case found && replaced(state, p):
		diags.AddError("Container project was replaced outside Terraform", replacedDetail(state, p))
		return p, false
	case found:
		p, found, err = waitIdle(ctx, c, r.data.Budget(buildingBudget), p)
		if err != nil {
			kit.AddError(diags, "Waiting for DSM container project", err)
			return p, false
		}
	}

	if !found {
		diags.AddError("Container project is missing on DSM", fmt.Sprintf("DSM no longer lists project %q. Refresh to see what Terraform plans next.", name))
		return p, false
	}

	current, err := dsmcontainer.Get(ctx, c, p.ID)

	switch {
	case client.ErrorCode(err) == dsmcontainer.CodeComposeMissing:
		diags.AddError("Compose file is missing", missingDetail(name, state.Path.ValueString(), modeOf(plan), plan.ComposeFile.ValueString()))
		return current, false
	case err != nil:
		kit.AddError(diags, "Reading DSM container project before update", err)
		return current, false
	}

	return current, true
}

// checkComposeFile refuses an update when DSM uses another compose file of
// the project folder than the configured one.
func (r *containerProjectResource) checkComposeFile(ctx context.Context, plan, state containerProjectResourceModel, diags *diag.Diagnostics) bool {
	folder, file := state.Path.ValueString(), plan.ComposeFile.ValueString()

	info, err := dsmcontainer.ShareInfo(ctx, r.data.Client, folder)
	if err != nil {
		kit.AddError(diags, "Reading the project folder before update", err)
		return false
	}

	if info.ComposeName() != path.Base(file) {
		diags.AddAttributeError(tfpath.Root("compose_file"), "DSM uses another compose file", usesOtherDetail(folder, info, file))
		return false
	}

	return true
}

// writeContent rewrites the compose file of the project current with content,
// and returns the project as it reads back. When DSM may have taken the write
// but cannot be read, state records the write, so a later destroy still knows
// the file as the provider's.
func (r *containerProjectResource) writeContent(ctx context.Context, out projectTarget, state containerProjectResourceModel, current dsmcontainer.Project, content string, diags *diag.Diagnostics) (dsmcontainer.Project, bool) {
	c := r.data.Client
	unread := true
	err := dsmcontainer.Update(ctx, c, current.ID, content)

	ok := kit.Settle(ctx, diags, kit.Write{
		Summary: "Updating DSM container project",
		Err:     err,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			p, err := dsmcontainer.Get(ctx, c, current.ID)

			unread = err != nil
			if unread {
				return false, err
			}

			current = p

			return *p.Content == content, nil
		},
		NotStored: fmt.Sprintf("Project %q's compose file reads back differently from the configuration.", current.Name),
	})

	if !ok && unread && (err == nil || client.OutcomeUnknown(err)) {
		state.WrittenContentSHA256 = types.StringValue(sha256Hex(content))
		diags.Append(out.state.Set(ctx, state)...)
	}

	return current, ok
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

		// A project that goes while the provider waits is as good as deleted.
		if p, found, err = waitIdle(ctx, c, r.data.Budget(buildingBudget), p); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM container project", err)
			return
		}
	}

	if found {
		// DSM stops a running project's containers itself.
		ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
			Summary: "Deleting DSM container project",
			Err:     dsmcontainer.Delete(ctx, c, p.ID),
			Budget:  r.data.Budget(readBackBudget),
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

	if kit.Known(state.WrittenContentSHA256) && modeOf(state) != modeFile {
		r.removeComposeFile(ctx, c, state.Path.ValueString(), state.WrittenContentSHA256.ValueString(), &resp.Diagnostics)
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
	case client.ErrorCode(err) == dsmcontainer.CodeShareMissing:
		return
	case err != nil:
		kit.AddWarning(diags, "Compose file left in place", err)
		return
	case !info.HasCompose:
		return
	case sha256Hex(info.Content) != written:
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

// opOptions are how the resource runs a project operation in mode. With
// compose_file, compose's output is withheld: its errors can quote the file,
// which may hold secrets.
func (r *containerProjectResource) opOptions(mode composeMode) opOptions {
	return opOptions{
		lostReply:      r.data.Budget(buildingBudget),
		shown:          r.data.Budget(readBackBudget),
		withholdOutput: mode == modeFile,
	}
}

// warnOpResult reports what an operation left to warn about. Its error is the
// caller's to report.
func warnOpResult(diags *diag.Diagnostics, result opResult) {
	if result.Warning != nil {
		kit.AddWarning(diags, "DSM reported an error, but the action took effect", result.Warning)
	}

	if result.Unshown != "" {
		// Unshown is one of DSM's known statuses, or "an unknown status".
		diags.AddWarning("Container project is not running",
			fmt.Sprintf("Compose finished without an error, but DSM reports the project %s: some containers may have exited. "+
				"See Container Manager > Project.", result.Unshown))
	}
}

// refresh reads the project after a write and saves it with model's
// configuration. It reports whether a read failed, as opposed to DSM
// answering without the project or with another one under its name.
func (r *containerProjectResource) refresh(ctx context.Context, out projectTarget, model containerProjectResourceModel, id string, diags *diag.Diagnostics) (unread bool) {
	name := model.Name.ValueString()
	p, found, err := dsmcontainer.Find(ctx, r.data.Client, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM container project after the change", err)
		return true
	case !found:
		kit.AddError(diags, "Reading DSM container project after the change", kit.Problemf("DSM no longer lists %s %q", kind, name))
		return false
	case p.ID != id:
		kit.AddError(diags, "Reading DSM container project after the change",
			kit.Problemf("DSM lists %s %q under another id: it was replaced outside Terraform", kind, name))
		return false
	}

	model.ID = types.StringValue(p.ID)

	return r.observe(ctx, out, model, p, diags)
}

// observe saves p with model's configuration, reading its compose content. It
// reports whether that read failed.
func (r *containerProjectResource) observe(ctx context.Context, out projectTarget, model containerProjectResourceModel, p dsmcontainer.Project, diags *diag.Diagnostics) (unread bool) {
	full, err := dsmcontainer.Get(ctx, r.data.Client, p.ID)

	switch {
	case client.ErrorCode(err) == dsmcontainer.CodeComposeMissing:
		model.ContentSHA256 = types.StringNull()

		if modeOf(model) == modeContent {
			model.Content = types.StringNull()
		}

		diags.AddWarning("Compose file is missing", missingDetail(p.Name, dsm.Deref(p.SharePath), modeOf(model), model.ComposeFile.ValueString()))
	case err != nil:
		kit.AddError(diags, "Reading DSM container project", err)
		return true
	default:
		model.ContentSHA256 = types.StringValue(sha256Hex(*full.Content))

		if modeOf(model) == modeContent {
			model.Content = types.StringValue(*full.Content)
		}

		p.Status = full.Status
	}

	if model.BuiltContentSHA256.IsNull() && up(p) && !model.ContentSHA256.IsNull() && model.ID.IsNull() {
		model.BuiltContentSHA256 = model.ContentSHA256
	}

	out.save(ctx, model, p, diags)

	return false
}

// projectTarget is where an operation saves a project: the state and identity
// of its response.
type projectTarget struct {
	state    *tfsdk.State
	identity *tfsdk.ResourceIdentity
}

// save writes p with model's configuration and hashes.
func (t projectTarget) save(ctx context.Context, model containerProjectResourceModel, p dsmcontainer.Project, diags *diag.Diagnostics) {
	model.ID = types.StringValue(p.ID)
	model.Name = types.StringValue(p.Name)
	model.Path = types.StringPointerValue(p.SharePath)
	model.Status = types.StringPointerValue(p.Status)

	if model.ContentSHA256.IsUnknown() {
		model.ContentSHA256 = types.StringNull()

		if p.Content != nil {
			model.ContentSHA256 = types.StringValue(sha256Hex(*p.Content))
		}
	}

	if model.BuiltContentSHA256.IsUnknown() {
		model.BuiltContentSHA256 = types.StringNull()
	}

	if model.WrittenContentSHA256.IsUnknown() {
		model.WrittenContentSHA256 = types.StringNull()
	}

	if !kit.Known(model.Running) {
		model.Running = types.BoolValue(up(p))
	}

	diags.Append(t.state.Set(ctx, model)...)

	if t.identity != nil {
		diags.Append(t.identity.Set(ctx, containerProjectIdentityModel{Name: types.StringValue(p.Name)})...)
	}
}

// replaced reports whether DSM's project carries a different id from the one
// in state: same name, different project.
func replaced(state containerProjectResourceModel, p dsmcontainer.Project) bool {
	return kit.Known(state.ID) && p.ID != state.ID.ValueString()
}

func replacedDetail(state containerProjectResourceModel, p dsmcontainer.Project) string {
	inState := state.ID.ValueString()
	if !kit.Known(state.ID) {
		inState = "none"
	}

	return kit.ReplacedDetail(kind, state.Name.ValueString(), "id", p.ID, inState)
}

func usesOtherDetail(folder string, info dsmcontainer.Folder, configured string) string {
	return fmt.Sprintf("DSM uses %s in folder %s, not %s: it prefers %s, in that order. Point compose_file at %s, or remove the other file.",
		info.ComposeName(), folder, path.Base(configured), strings.Join(dsmcontainer.ComposeFileNames, ", "), folder+"/"+info.ComposeName())
}

// missingDetail explains a project whose compose file is gone.
func missingDetail(name, folder string, mode composeMode, composeFile string) string {
	if mode == modeFile {
		return fmt.Sprintf("Project %q has no compose file in %s, so every build fails. Restore %s; the provider never writes it.", name, folder, composeFile)
	}

	return fmt.Sprintf("Project %q has no compose file in %s. The next plan replaces the project, which writes the file again.", name, folder)
}
