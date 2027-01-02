package pkgcenter

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmpkgcenter "github.com/emberstack/terraform-provider-synology/internal/dsm/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const (
	packageKind = "package"

	// packageLock serialises Package Center operations, which DSM refuses to
	// overlap.
	packageLock = "SYNO.Core.Package"

	defaultCreateTimeout = 20 * time.Minute
	defaultUpdateTimeout = 15 * time.Minute
	defaultDeleteTimeout = 15 * time.Minute

	// waitMargin is what a wait leaves of the operation's timeout, so that its
	// last read of DSM still gets an answer.
	waitMargin = 10 * time.Second
)

var (
	_ resource.ResourceWithConfigure   = (*packageResource)(nil)
	_ resource.ResourceWithImportState = (*packageResource)(nil)
	_ resource.ResourceWithIdentity    = (*packageResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*packageResource)(nil)
)

// NewPackageResource returns the synology_package resource.
func NewPackageResource() resource.Resource {
	return &packageResource{}
}

type packageResource struct {
	data *kit.ProviderData
}

type packageResourceModel struct {
	ID                 types.String   `tfsdk:"id"`
	Name               types.String   `tfsdk:"name"`
	Volume             types.String   `tfsdk:"volume"`
	Running            types.Bool     `tfsdk:"running"`
	DeletionProtection types.Bool     `tfsdk:"deletion_protection"`
	DisplayName        types.String   `tfsdk:"display_name"`
	Version            types.String   `tfsdk:"version"`
	Status             types.String   `tfsdk:"status"`
	InstallType        types.String   `tfsdk:"install_type"`
	Startable          types.Bool     `tfsdk:"startable"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

type packageIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *packageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_package"
}

func (r *packageResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A package installed from Synology's catalogue in Package Center, such as PDF Viewer, and whether it runs. " +
			"The provider installs the catalogue's current version the way Package Center's quick install does: DSM downloads it from " +
			"Synology, so DSM needs Internet access. It changes one package at a time and never adopts an installed one: declare the " +
			"packages it depends on as `synology_package` resources of their own, and import a package DSM has already. Paid, beta and " +
			"third-party packages, and those that need Package Center's installation wizard, are installed in Package Center and then " +
			"imported. A package's licence agreement is neither shown nor accepted (the `synology_package_eula` data source reads it), " +
			"and installing a package that has one has not been verified on a DSM. " +
			"Upgrades are not managed: `version` shows what DSM has.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The package's id, the same as `name`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "The package's id in Package Center, such as `PDFViewer` (`synology_package_catalog` lists them). Changing it " +
					"replaces the package.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"volume": schema.StringAttribute{
				Description: "The volume to install the package on, such as `/volume1`. Unset, DSM's only volume for packages is used; " +
					"with several, set it. A package DSM installs with DSM itself, whose `install_type` is `system`, goes on no volume " +
					"whatever volume it is sent: leave volume unset for one, and it is null. DSM cannot move a package, so changing it " +
					"is refused.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"running": schema.BoolAttribute{
				Description: "Whether the package runs. Unset, the package is started once installed and its run state is not managed " +
					"afterwards. Only packages that can be started and stopped (`startable`) take it, and a start or stop that would " +
					"start or stop other packages too is refused.",
				Optional: true,
				Computed: true,
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to uninstall the package, which can delete its data. Defaults to true; an " +
					"imported package is protected. Even when false, a package is not uninstalled when Package Center does not offer it, " +
					"asks questions first (an uninstall wizard), or would uninstall other packages too.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"display_name": schema.StringAttribute{
				Description:   "The package's name as Package Center shows it, such as `PDF Viewer`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"version": schema.StringAttribute{
				Description:   "The installed version, such as `1.3.1-1233`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				Description: "DSM's status of the package: `running` or `stop`, a status DSM is working in (such as `installing`), or " +
					"one of a package that cannot run (such as `broken` or `start_failed`).",
				Computed: true,
			},
			"install_type": schema.StringAttribute{
				Description:   "`system` for a package DSM itself depends on, empty otherwise.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"startable": schema.BoolAttribute{
				Description:   "Whether the package can be started and stopped.",
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{
				Create: true, Update: true, Delete: true,
				CreateDescription: "Bounds an install, its download included. Packages are changed one at a time; waiting for another " +
					"`synology_package` does not count. Defaults to 20m.",
				UpdateDescription: "Bounds a start or stop, not counting the wait for another `synology_package`. Defaults to 15m.",
				DeleteDescription: "Bounds an uninstall, not counting the wait for another `synology_package`. Defaults to 15m.",
			}),
		},
	}
}

func (r *packageResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{
				Description:       "The package's id in Package Center, such as `PDFViewer`.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *packageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *packageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state packageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if req.Plan.Raw.IsNull() {
		if state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool() {
			resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(packageKind, name))
		}

		return
	}

	var plan packageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if plan.Name.ValueString() != name {
		return
	}

	if kit.Known(plan.Volume) && plan.Volume.ValueString() != state.Volume.ValueString() {
		detail := fmt.Sprintf("Package %q is installed on %q. DSM cannot move a package to %q; uninstall it and install it again there, which can lose its data.",
			name, state.Volume.ValueString(), plan.Volume.ValueString())
		if state.Volume.IsNull() {
			detail = fmt.Sprintf("DSM lists package %q on no volume, as it does a package installed with DSM itself, and cannot move it to %q; leave volume unset.",
				name, plan.Volume.ValueString())
		}

		resp.Diagnostics.AddAttributeError(path.Root("volume"), "Moving a package is not supported", detail)
	}

	var running types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("running"), &running)...)

	switch {
	case running.IsUnknown():
		// Known at apply, which starts or stops the package then. Until then
		// the plan promises neither a run state nor a status.
	case running.IsNull():
		// Not managed: the plan keeps what state shows, but not the status,
		// since the package may start or stop before the apply reads it.
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("running"), state.Running)...)
	case running.Equal(state.Running):
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), state.Status)...)
	case !state.Startable.ValueBool():
		resp.Diagnostics.AddAttributeError(path.Root("running"), "Package cannot be started or stopped", notStartableDetail(name))
	}
}

// budget is how long a wait may last: what is left of ctx's deadline, which is
// the operation's timeout, less a margin.
func (r *packageResource) budget(ctx context.Context) time.Duration {
	deadline, _ := ctx.Deadline()
	left := time.Until(deadline)

	return r.data.Budget(max(0, left-min(left/10, waitMargin)))
}

func (r *packageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan packageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Create(ctx, defaultCreateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := plan.Name.ValueString()

	// The timeout starts once it is this package's turn.
	defer dsm.Serialize(c, packageLock)()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	entry, volume, ok := r.prepareInstall(ctx, c, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	// A system package is not on the volume it is sent: state takes what DSM
	// lists.
	if !entry.System() {
		plan.Volume = types.StringValue(volume)
	}

	run := !kit.Known(plan.Running) || plan.Running.ValueBool()

	task, err := dsmpkgcenter.Install(ctx, c, entry, volume, run)
	if err != nil && !client.OutcomeUnknown(err) {
		kit.AddError(&resp.Diagnostics, "Installing DSM package", err)
		return
	}

	in := r.waitInstalled(ctx, c, name, task)
	if !in.found {
		reportNotInstalled(&resp.Diagnostics, name, err, in)
		return
	}

	p := in.pkg

	if err != nil {
		kit.AddWarning(&resp.Diagnostics, "DSM's answer to the install was lost, but it lists the package", err)
	}

	if in.failure != nil {
		kit.AddWarning(&resp.Diagnostics, "DSM reported the install failed, but lists the package", in.failure)
	}

	if !in.done {
		if in.err != nil {
			kit.AddWarning(&resp.Diagnostics, "Waiting for DSM to install the package", in.err)
		}

		resp.Diagnostics.AddWarning("DSM may still be installing the package",
			fmt.Sprintf("The wait for package %q ended while DSM reports it %s. The install goes on by itself, so the package is saved to state, "+
				"and the next refresh reads its status. Raise timeouts.create to wait longer.", name, statusText(p)))
		save(ctx, &resp.State, resp.Identity, observe(plan, p), &resp.Diagnostics)

		return
	}

	c.ReloadAPIs()

	if entry.Version != p.Version {
		versionWarning(&resp.Diagnostics, name, entry.Version, p.Version)
	}

	if kit.Known(plan.Running) && !p.Faulty() && p.Running() != plan.Running.ValueBool() {
		p = r.settleRunAfterInstall(ctx, c, p, plan.Running.ValueBool(), &resp.Diagnostics)
	}

	save(ctx, &resp.State, resp.Identity, observe(plan, p), &resp.Diagnostics)

	if p.Faulty() {
		resp.Diagnostics.AddError("DSM package installed, but it cannot run",
			fmt.Sprintf("DSM installed package %q, but reports it %s. It is saved as tainted; see Package Center for the cause.", name, statusText(p)))
	}
}

// settleRunAfterInstall starts or stops a package the install just left in
// the other run state, and returns it as DSM last showed it. The package is
// installed, so a start or stop that fails is a warning: an error would taint
// it, and the next apply would uninstall and reinstall it, losing its data.
// State keeps the planned running (anything else would be an inconsistent
// result) with DSM's status; the next refresh reads running from DSM, so the
// next plan starts or stops it again.
func (r *packageResource) settleRunAfterInstall(ctx context.Context, c *client.Client, p dsmpkgcenter.Package, run bool, diags *diag.Diagnostics) dsmpkgcenter.Package {
	var runDiags diag.Diagnostics

	q, ok := r.setRunning(ctx, c, p, run, &runDiags)
	if ok {
		diags.Append(runDiags...)
		return q
	}

	op := runOperationFor(run)

	diags.AddWarning("DSM package installed, but not "+op.done,
		fmt.Sprintf("DSM installed package %q, but it could not %s it; the warnings below say why. The package is saved as installed, "+
			"not tainted, and DSM reports it %s. The next plan reads its run state from DSM and plans to %s it again.", p.ID, op.name, statusText(q), op.name))

	for _, d := range runDiags {
		if d.Severity() == diag.SeverityError {
			diags.AddWarning(d.Summary(), d.Detail())
			continue
		}

		diags.Append(d)
	}

	return q
}

// prepareInstall runs every check before an install, and returns the
// catalogue entry and the volume to install on.
func (r *packageResource) prepareInstall(ctx context.Context, c *client.Client, plan packageResourceModel, diags *diag.Diagnostics) (dsmpkgcenter.CatalogEntry, string, bool) {
	name := plan.Name.ValueString()
	refuse := func(d diag.Diagnostic) (dsmpkgcenter.CatalogEntry, string, bool) {
		diags.Append(d)
		return dsmpkgcenter.CatalogEntry{}, "", false
	}
	fail := func(summary string, err error) (dsmpkgcenter.CatalogEntry, string, bool) {
		kit.AddError(diags, summary, err)
		return dsmpkgcenter.CatalogEntry{}, "", false
	}

	if !checkNotInstalled(ctx, c, name, diags) {
		return dsmpkgcenter.CatalogEntry{}, "", false
	}

	entry, found, err := dsmpkgcenter.FindInCatalog(ctx, c, name, false)
	if err != nil {
		return fail("Reading Package Center's catalogue", err)
	}

	if d := catalogueRefusal(name, entry, found); d != nil {
		return refuse(d)
	}

	// Before the queue, which the operation waited for may change.
	env, err := r.waitUnoccupied(ctx, c, entry)

	switch {
	case err != nil:
		return fail("Checking Package Center before install", err)
	case env.Occupied:
		return refuse(diag.NewErrorDiagnostic("Package Center is busy",
			"Package Center is still running another operation. Retry once it has finished, or raise timeouts.create to wait longer."))
	}

	// Again, since the operation waited for may have installed this package.
	if !checkNotInstalled(ctx, c, name, diags) {
		return dsmpkgcenter.CatalogEntry{}, "", false
	}

	queue, err := dsmpkgcenter.InstallQueue(ctx, c, entry)
	if err != nil {
		return fail("Reading what installing the package takes", err)
	}

	if d := queueRefusal(name, queue); d != nil {
		return refuse(d)
	}

	volume, d := chooseVolume(entry, plan.Volume, env.Volumes)
	if d != nil {
		return refuse(d)
	}

	if err := dsmpkgcenter.Feasible(ctx, c, dsmpkgcenter.FeasibilityInstall, name); err != nil {
		return fail("Checking whether DSM can install the package", explainRefusal(err, name, "install"))
	}

	return entry, volume, true
}

// checkNotInstalled returns true when DSM does not list package name. Otherwise,
// or when DSM's packages cannot be read, it adds an error to diags.
func checkNotInstalled(ctx context.Context, c *client.Client, name string, diags *diag.Diagnostics) bool {
	_, exists, err := dsmpkgcenter.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM packages before install", err)
		return false
	case exists:
		diags.Append(nameError("Package is already installed",
			fmt.Sprintf("DSM already has package %q. The provider never adopts an installed package; import it with an import block instead.", name)))

		return false
	}

	return true
}

func nameError(summary, detail string) diag.Diagnostic {
	return diag.NewAttributeErrorDiagnostic(path.Root("name"), summary, detail)
}

// catalogueRefusal says why the provider does not install the catalogue's entry
// for name, or returns nil.
func catalogueRefusal(name string, entry dsmpkgcenter.CatalogEntry, found bool) diag.Diagnostic {
	switch {
	case !found:
		return nameError("Package is not in the catalogue",
			fmt.Sprintf("Package Center's catalogue for this DSM has no package %q. Package ids are case-sensitive; the "+
				"synology_package_catalog data source lists them.", name))
	case entry.Paid:
		return nameError("Paid packages are not installed", fmt.Sprintf("Package %q is not free; buy and install it in Package Center, then import it.", name))
	case !entry.FromSynology():
		return nameError("Package is not from Synology", fmt.Sprintf("Package %q does not come from Synology's catalogue; the provider installs only those.", name))
	case !entry.QuickInstall:
		return nameError("Package needs the installation wizard",
			fmt.Sprintf("Package %q is installed through Package Center's installation wizard, which the provider does not run. Install it "+
				"in Package Center, then import it.", name))
	}

	return nil
}

// queueRefusal says why DSM's plan for installing name cannot be carried out by
// installing name alone, or returns nil.
func queueRefusal(name string, queue dsmpkgcenter.Queue) diag.Diagnostic {
	others := slices.DeleteFunc(slices.Clone(queue.Packages), func(id string) bool { return id == name })
	unavailable := slices.Concat(queue.Missing, queue.Broken, queue.Paused)

	switch {
	case len(queue.Conflicts) > 0:
		return nameError("Package conflicts with an installed package",
			fmt.Sprintf("DSM cannot install %q next to installed packages: %s.", name, conflictText(queue.Conflicts)))
	case len(unavailable) > 0:
		return nameError("DSM cannot install the package",
			fmt.Sprintf("Installing %q needs packages DSM cannot install now: %s.", name, strings.Join(unavailable, ", ")))
	case len(others) > 0:
		return nameError("Package needs other packages",
			fmt.Sprintf("Installing %q also installs %s. Declare each as its own synology_package resource and add them to this "+
				"resource's depends_on, so Terraform manages every package it installs.", name, strings.Join(others, ", ")))
	case len(queue.Packages) == 0:
		return nameError("DSM cannot install the package",
			fmt.Sprintf("DSM lists no step for installing %q and gives no reason; see Package Center.", name))
	}

	return nil
}

// chooseVolume returns the volume to install entry on: the configured one, or
// DSM's only one. offered are the volumes DSM offers for packages. A system
// package takes none: DSM installs it with DSM itself whatever volume the
// install names, and Package Center asks none for it, so it is sent the first.
func chooseVolume(entry dsmpkgcenter.CatalogEntry, configured types.String, offered []string) (string, diag.Diagnostic) {
	volumeError := func(summary, detail string) (string, diag.Diagnostic) {
		return "", diag.NewAttributeErrorDiagnostic(path.Root("volume"), summary, detail)
	}

	volume := configured.ValueString()

	switch {
	case len(offered) == 0:
		return volumeError("No volume for packages", "DSM offers no volume to install packages on. Create a volume in Storage Manager first.")
	case entry.System() && kit.Known(configured):
		return volumeError("Package takes no volume",
			fmt.Sprintf("DSM installs package %q with DSM itself and lists it on no volume, whatever volume the install names; leave volume unset.", entry.ID))
	case entry.System():
		return offered[0], nil
	case kit.Known(configured) && !slices.Contains(offered, volume):
		return volumeError("Volume cannot hold packages",
			fmt.Sprintf("DSM does not offer %s for packages; it offers %s.", volume, strings.Join(offered, ", ")))
	case kit.Known(configured):
		return volume, nil
	case len(offered) > 1:
		return volumeError("Choose a volume",
			fmt.Sprintf("DSM offers %s for packages; set volume to one of them.", strings.Join(offered, ", ")))
	}

	return offered[0], nil
}

// waitUnoccupied waits while Package Center runs another operation, such as an
// update DSM started by itself, and returns what it answered last.
func (r *packageResource) waitUnoccupied(ctx context.Context, c *client.Client, entry dsmpkgcenter.CatalogEntry) (dsmpkgcenter.Environment, error) {
	var env dsmpkgcenter.Environment

	_, err := kit.Converge(ctx, r.budget(ctx), func(ctx context.Context) (bool, error) {
		var err error
		env, err = dsmpkgcenter.CheckEnvironment(ctx, c, entry)

		return err == nil && !env.Occupied, err
	})

	return env, err
}

// installation is what became of an install that was sent.
type installation struct {
	// pkg is the package as DSM last listed it; found is false when DSM did
	// not list it.
	pkg   dsmpkgcenter.Package
	found bool
	// done reports that DSM has finished with the package. Otherwise the wait
	// ended first: at the timeout, or on err.
	done bool
	err  error
	// failure is the failure DSM's task reported, if any.
	failure *kit.Problem
}

// waitInstalled follows an install until DSM lists the package and is no
// longer working on it, or its task has failed and left no package. task is ""
// when the install's reply was lost.
func (r *packageResource) waitInstalled(ctx context.Context, c *client.Client, name, task string) installation {
	var in installation

	finished := task == ""

	in.done, in.err = kit.Converge(ctx, r.budget(ctx), func(ctx context.Context) (bool, error) {
		var statusErr error

		if !finished {
			var s dsmpkgcenter.Task

			s, statusErr = dsmpkgcenter.Status(ctx, c, task)
			finished = statusErr == nil && s.Finished

			if finished && s.Success != nil && !*s.Success {
				in.failure = taskError(name, s.Code)
			}
		}

		// Read also when the task's status could not be: whether DSM lists the
		// package decides whether it is saved.
		p, found, err := dsmpkgcenter.Find(ctx, c, name)
		if err != nil {
			return false, err
		}

		in.pkg, in.found = p, found

		if statusErr != nil {
			return false, statusErr
		}

		if !found {
			return in.failure != nil, nil
		}

		return finished && !p.Busy(), nil
	})

	return in
}

// reportNotInstalled reports an install after which DSM does not list the
// package. sendErr is the error of an install whose outcome was unknown, or
// nil.
func reportNotInstalled(diags *diag.Diagnostics, name string, sendErr error, in installation) {
	if sendErr != nil {
		kit.AddError(diags, "Installing DSM package", sendErr)
	}

	if in.err != nil {
		kit.AddError(diags, "Waiting for DSM to install the package", in.err)
	}

	if in.failure != nil {
		kit.AddError(diags, "Installing DSM package", in.failure)
		return
	}

	diags.AddError("DSM package not saved to state",
		fmt.Sprintf("DSM did not list package %q in the time allowed, so it is not in state. If DSM is still installing it, import it "+
			"with an import block once Package Center shows it.", name))
}

func (r *packageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state packageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	p, found, err := dsmpkgcenter.Find(ctx, r.data.Client, state.Name.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM package", err)
		return
	}

	if !found {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, packageIdentityModel{Name: state.Name})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	// An import has only the name: the package is protected, and its run
	// state shows what DSM has.
	if !kit.Known(state.DeletionProtection) {
		state.DeletionProtection = types.BoolValue(true)
	}

	state.Running = types.BoolValue(p.Running())

	save(ctx, &resp.State, resp.Identity, observe(state, p), &resp.Diagnostics)
}

func (r *packageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config packageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Update(ctx, defaultUpdateTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name := state.Name.ValueString()

	// The timeout starts once it is this package's turn.
	defer dsm.Serialize(c, packageLock)()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	p, found, err := dsmpkgcenter.Find(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM package before update", err)
		return
	}

	run := found && runChangeDue(config.Running, state.Running, p)
	if run {
		if p, found, err = r.waitIdle(ctx, c, p); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM package", err)
			return
		}
	}

	if !found {
		resp.Diagnostics.AddError("Package is missing on DSM", fmt.Sprintf("DSM no longer lists package %q. Refresh to see what Terraform plans next.", name))
		return
	}

	if run && p.Running() != config.Running.ValueBool() {
		var ok bool
		if p, ok = r.setRunning(ctx, c, p, config.Running.ValueBool(), &resp.Diagnostics); !ok {
			return
		}
	}

	save(ctx, &resp.State, resp.Identity, keepPlanned(plan, observe(plan, p)), &resp.Diagnostics)
}

// runChangeDue reports whether an update may have to start or stop p. Only a
// configured running is acted on: unset, the plan carries the state's value,
// and DSM may have started or stopped the package since.
func runChangeDue(configured, prior types.Bool, p dsmpkgcenter.Package) bool {
	if !kit.Known(configured) {
		return false
	}

	return p.Running() != configured.ValueBool() || !configured.Equal(prior)
}

func (r *packageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state packageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool() {
		resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(packageKind, name))
		return
	}

	timeout, diags := state.Timeouts.Delete(ctx, defaultDeleteTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	// The timeout starts once it is this package's turn.
	defer dsm.Serialize(c, packageLock)()

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	p, found, err := dsmpkgcenter.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM package before uninstall", err)
		return
	case !found:
		return
	case p.CanUninstall != nil && !*p.CanUninstall:
		resp.Diagnostics.AddError("DSM does not let the package be uninstalled",
			fmt.Sprintf("Package Center does not offer to uninstall package %q. Remove it from Terraform with a removed block (lifecycle { destroy = false }).", name))
		return
	case p.UninstallPages != nil && *p.UninstallPages:
		resp.Diagnostics.AddError("Package has an uninstall wizard",
			fmt.Sprintf("Package %q asks questions when it is uninstalled, such as whether to keep its data, which the provider does not answer. "+
				"Uninstall it in Package Center, then remove it from Terraform with a removed block (lifecycle { destroy = false }).", name))
		return
	}

	p, found, err = r.waitIdle(ctx, c, p)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Waiting for DSM package", err)
		return
	case !found:
		return
	}

	if !touchesOnlyItself(ctx, c, p, dsmpkgcenter.OperationUninstall, &resp.Diagnostics) {
		return
	}

	if err := dsmpkgcenter.Feasible(ctx, c, dsmpkgcenter.FeasibilityUninstall, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Checking whether DSM can uninstall the package", explainRefusal(err, name, dsmpkgcenter.OperationUninstall))
		return
	}

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Uninstalling DSM package",
		Err:     dsmpkgcenter.Uninstall(ctx, c, p),
		Budget:  r.budget(ctx),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmpkgcenter.Find(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmpkgcenter.CodeNotInstalled },
		NotStored:   fmt.Sprintf("DSM still lists package %q.", name),
	})
	if ok {
		c.ReloadAPIs()
	}
}

func (r *packageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

// waitIdle waits while DSM works on the package, such as an install someone
// started in Package Center. It returns the package as DSM last listed it, and
// false when DSM no longer does.
func (r *packageResource) waitIdle(ctx context.Context, c *client.Client, p dsmpkgcenter.Package) (dsmpkgcenter.Package, bool, error) {
	if !p.Busy() {
		return p, true, nil
	}

	gone := false

	done, err := kit.Converge(ctx, r.budget(ctx), func(ctx context.Context) (bool, error) {
		q, found, err := dsmpkgcenter.Find(ctx, c, p.ID)

		switch {
		case err != nil:
			return false, err
		case !found:
			gone = true
			return true, nil
		}

		p = q

		return !q.Busy(), nil
	})
	if err == nil && !done {
		err = kit.Problemf("DSM still reports package %q %s; retry once Package Center has finished", p.ID, statusText(p))
	}

	return p, !gone, err
}

// touchesOnlyItself checks that an operation on p changes no other package, and
// reports the ones it would.
func touchesOnlyItself(ctx context.Context, c *client.Client, p dsmpkgcenter.Package, operation string, diags *diag.Diagnostics) bool {
	steps, err := dsmpkgcenter.Steps(ctx, c, p, operation)
	if err != nil {
		kit.AddError(diags, "Reading what the operation takes", err)
		return false
	}

	var others []string

	for _, s := range steps {
		if s.Package != p.ID {
			others = append(others, s.Package)
		}
	}

	if len(others) == 0 {
		return true
	}

	diags.AddError("The operation would change other packages",
		fmt.Sprintf("To %s package %q, DSM would also %s %s. The provider changes one package at a time: %s.",
			operation, p.ID, operation, strings.Join(others, ", "), map[string]string{
				dsmpkgcenter.OperationStart:     "start those first",
				dsmpkgcenter.OperationStop:      "stop the packages that depend on it first",
				dsmpkgcenter.OperationUninstall: "uninstall the packages that depend on it first",
			}[operation]))

	return false
}

// runOperation is a start or a stop.
type runOperation struct {
	// name is the operation's name in DSM's queue, and the verb in messages.
	name string
	// check is its feasibility check.
	check string
	send  func(context.Context, *client.Client, dsmpkgcenter.Package) error
	// status is what DSM reports once it is done.
	status string
	// doing, done and state word it in messages.
	doing, done, state string
}

var (
	startOperation = runOperation{
		name: dsmpkgcenter.OperationStart, check: dsmpkgcenter.FeasibilityStart, send: dsmpkgcenter.Start, status: dsmpkgcenter.StatusRunning,
		doing: "Starting", done: "started", state: "running",
	}
	stopOperation = runOperation{
		name: dsmpkgcenter.OperationStop, check: dsmpkgcenter.FeasibilityStop, send: dsmpkgcenter.Stop, status: dsmpkgcenter.StatusStopped,
		doing: "Stopping", done: "stopped", state: "stopped",
	}
)

// runOperationFor returns what makes a package run, or stop.
func runOperationFor(run bool) runOperation {
	if run {
		return startOperation
	}

	return stopOperation
}

// setRunning starts or stops p and waits until DSM shows it.
func (r *packageResource) setRunning(ctx context.Context, c *client.Client, p dsmpkgcenter.Package, run bool, diags *diag.Diagnostics) (dsmpkgcenter.Package, bool) {
	if p.Startable == nil || !*p.Startable {
		diags.AddAttributeError(path.Root("running"), "Package cannot be started or stopped", notStartableDetail(p.ID))
		return p, false
	}

	op := runOperationFor(run)

	if !touchesOnlyItself(ctx, c, p, op.name, diags) {
		return p, false
	}

	if err := dsmpkgcenter.Feasible(ctx, c, op.check, p.ID); err != nil {
		kit.AddError(diags, "Checking whether DSM can "+op.name+" the package", explainRefusal(err, p.ID, op.name))
		return p, false
	}

	current := p

	ok := kit.Settle(ctx, diags, kit.Write{
		Summary: op.doing + " DSM package",
		Err:     op.send(ctx, c, p),
		Budget:  r.budget(ctx),
		Done: func(ctx context.Context) (bool, error) {
			q, found, err := dsmpkgcenter.Find(ctx, c, p.ID)

			switch {
			case err != nil:
				return false, err
			case !found:
				return false, kit.Problemf("DSM no longer lists package %q", p.ID)
			}

			current = q

			return q.StatusIs(op.status), nil
		},
		// Built before the read-back runs, so it names the state waited for
		// rather than a status DSM reported.
		NotStored: fmt.Sprintf("DSM answered, but did not report package %q %s within the wait; Package Center shows its status.", p.ID, op.state),
	})

	return current, ok
}

// observe returns m, a plan or a prior state, with what DSM shows of p.
func observe(m packageResourceModel, p dsmpkgcenter.Package) packageResourceModel {
	m.ID = types.StringValue(p.ID)
	m.Name = types.StringValue(p.ID)
	m.DisplayName = types.StringValue(p.DisplayName)
	m.Version = types.StringValue(p.Version)
	m.Status = types.StringPointerValue(p.Status)
	m.InstallType = types.StringValue("")
	m.Startable = types.BoolValue(p.Startable != nil && *p.Startable)

	if p.InstallType != nil {
		m.InstallType = types.StringValue(*p.InstallType)
	}

	// While DSM works on a package, its list may not name the volume: the known
	// one stays.
	if v := p.Volume(); v != "" {
		m.Volume = types.StringValue(v)
	} else if !p.Busy() || m.Volume.IsUnknown() {
		m.Volume = types.StringNull()
	}

	if !kit.Known(m.Running) {
		m.Running = types.BoolValue(p.Running())
	}

	return m
}

// keepPlanned returns m with every value the plan already promised. DSM updates
// packages by itself, also between the plan and the apply, and Terraform rejects
// a result that differs from the plan; the next refresh reads what DSM has.
func keepPlanned(plan, m packageResourceModel) packageResourceModel {
	for _, v := range []struct {
		planned  types.String
		observed *types.String
	}{
		{plan.Volume, &m.Volume},
		{plan.DisplayName, &m.DisplayName},
		{plan.Version, &m.Version},
		{plan.Status, &m.Status},
		{plan.InstallType, &m.InstallType},
	} {
		if !v.planned.IsUnknown() {
			*v.observed = v.planned
		}
	}

	if !plan.Startable.IsUnknown() {
		m.Startable = plan.Startable
	}

	return m
}

// save writes m to state and identity.
func save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m packageResourceModel, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, packageIdentityModel{Name: m.Name})...)
	}
}

// explainRefusal words a refusal of DSM's feasibility check, which may be final
// or only ask for a confirmation; what tells the two apart was never recorded.
func explainRefusal(err error, name, operation string) error {
	if client.ErrorCode(err) == dsmpkgcenter.CodeNotFeasible {
		return kit.Problemf("DSM's feasibility check refused to %s package %q. Package Center shows why, or asks you to confirm, when you %s it there. "+
			"DSM's answer: %s", operation, name, operation, err)
	}

	return err
}

// taskError words an install task that failed.
func taskError(name string, code int) *kit.Problem {
	if code != 0 {
		return kit.Problemf("DSM could not install package %q: DSM error %d (%s)", name, code, dsmpkgcenter.CodeMeaning(code))
	}

	return kit.Problemf("DSM could not install package %q; see Package Center", name)
}

// statusText is p's status for a message.
func statusText(p dsmpkgcenter.Package) string {
	if p.Status == nil {
		return "without a status"
	}

	return *p.Status
}

// conflictText words DSM's conflicts, "a::b" each.
func conflictText(conflicts []string) string {
	var out []string

	for _, c := range conflicts {
		_, other, ok := strings.Cut(c, "::")
		if !ok {
			other = c
		}

		out = append(out, other)
	}

	return strings.Join(out, ", ")
}

func notStartableDetail(name string) string {
	return fmt.Sprintf("Package %q cannot be started or stopped; leave running unset.", name)
}

// versionWarning warns when DSM installed another version than the catalogue
// listed, as when the catalogue changed during the install.
func versionWarning(diags *diag.Diagnostics, name, listed, installed string) {
	diags.AddWarning("DSM installed another version",
		fmt.Sprintf("Package Center's catalogue listed version %s of package %q, but DSM installed %s.", listed, name, installed))
}
