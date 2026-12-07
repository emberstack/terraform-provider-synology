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

// readBackBudget bounds how long the provider waits for DSM to show a
// package started, stopped, installed or uninstalled after DSM answered, and
// for a package another operation is busy with.
const readBackBudget = 5 * time.Minute

// installBudget bounds how long the provider follows an install DSM
// accepted; the create timeout bounds it too.
const installBudget = 20 * time.Minute

const (
	kind = "package"

	// lockKey serialises Package Center operations, which DSM refuses to
	// overlap.
	lockKey = "SYNO.Core.Package"

	defaultCreateTimeout = 20 * time.Minute
	defaultUpdateTimeout = 15 * time.Minute
	defaultDeleteTimeout = 15 * time.Minute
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
			"Synology, so DSM needs Internet access. Creating refuses a package that is installed already (import it instead), a paid " +
			"package, one that needs Package Center's installation wizard, one with a licence agreement, one that conflicts with an " +
			"installed package, and one that needs other packages DSM has not installed: declare those as their own `synology_package` " +
			"resources first. Beta packages and packages from other sources are not installed. Those, paid packages, and packages that " +
			"need the wizard or have a licence agreement can be installed in Package Center and then imported. Upgrades are not " +
			"managed: `version` shows what DSM has. Uninstalling a package can delete its data, so `deletion_protection` defaults to " +
			"true; system packages, packages DSM does not let uninstall, packages with an uninstall wizard and packages others depend " +
			"on are never uninstalled. Starting or stopping a package that would start or stop other packages too is refused. An " +
			"install, start, stop or uninstall refused because it would touch other packages names them.",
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
					"with several, set it. Null for a system package, which DSM installs with itself. DSM cannot move a package, so " +
					"changing it is refused.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"running": schema.BoolAttribute{
				Description: "Whether the package runs. Unset, the package is started once installed and its run state is not managed " +
					"afterwards. Only packages that can be started and stopped (`startable`) take it.",
				Optional: true,
				Computed: true,
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to uninstall the package, which can delete its data. Defaults to true; an " +
					"imported package is protected.",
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
				CreateDescription: "Bounds an install, its download included. Defaults to 20m.",
				UpdateDescription: "Bounds a start or stop. Defaults to 15m.",
				DeleteDescription: "Bounds an uninstall. Defaults to 15m.",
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
		switch {
		case state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool():
			resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(kind, name))
		case state.InstallType.ValueString() == dsmpkgcenter.InstallTypeSystem:
			resp.Diagnostics.AddError("System packages are not uninstalled", systemDetail(name))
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

	if known(plan.Volume) && plan.Volume.ValueString() != state.Volume.ValueString() {
		resp.Diagnostics.AddAttributeError(path.Root("volume"), "Moving a package is not supported",
			fmt.Sprintf("Package %q is installed on %q. DSM cannot move a package to %q; uninstall it and install it again there, which can lose its data.",
				name, state.Volume.ValueString(), plan.Volume.ValueString()))
	}

	var configured types.Bool
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("running"), &configured)...)

	if plan.Running.IsUnknown() || plan.Running.IsNull() {
		plan.Running = state.Running
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("running"), state.Running)...)
	}

	if plan.Running.Equal(state.Running) {
		// Unset, running is not managed, and the package may start or stop
		// before the apply reads it.
		if !configured.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), state.Status)...)
		}

		return
	}

	if !state.Startable.ValueBool() {
		resp.Diagnostics.AddAttributeError(path.Root("running"), "Package cannot be started or stopped", notStartableDetail(name))
	}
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

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	name := plan.Name.ValueString()

	defer dsm.Serialize(c, lockKey)()

	entry, volume, ok := r.prepareInstall(ctx, c, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	run := plan.Running.IsUnknown() || plan.Running.IsNull() || plan.Running.ValueBool()

	task, err := dsmpkgcenter.Install(ctx, c, name, volume, run)
	if err != nil && !client.OutcomeUnknown(err) {
		kit.AddError(&resp.Diagnostics, "Installing DSM package", err)
		return
	}

	p, failure, waitErr := r.waitInstalled(ctx, c, name, task)
	if waitErr != nil {
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Installing DSM package", err)
		}

		kit.AddError(&resp.Diagnostics, "Waiting for DSM to install the package", waitErr)

		return
	}

	if err != nil {
		kit.AddWarning(&resp.Diagnostics, "DSM's answer to the install was lost, but the package is installed", err)
	}

	if failure != nil {
		kit.AddWarning(&resp.Diagnostics, "DSM reported the install failed, but lists the package", failure)
	}

	c.ReloadAPIs(ctx)

	if entry.Version != p.Version {
		versionWarning(&resp.Diagnostics, name, entry.Version, p.Version)
	}

	if !plan.Running.IsUnknown() && !plan.Running.IsNull() && !p.Faulty() && p.Running() != plan.Running.ValueBool() {
		p = r.settleRunAfterInstall(ctx, c, p, plan.Running.ValueBool(), &resp.Diagnostics)
	}

	r.save(ctx, &resp.State, resp.Identity, plan, p, &resp.Diagnostics)

	if p.Faulty() {
		resp.Diagnostics.AddError("DSM package installed, but it cannot run",
			fmt.Sprintf("DSM installed package %q, but reports it %s. It is saved as tainted; see Package Center for the cause.", name, status(p)))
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

	verb := map[bool]string{true: "start", false: "stop"}[run]

	diags.AddWarning("DSM package installed, but not "+map[bool]string{true: "started", false: "stopped"}[run],
		fmt.Sprintf("DSM installed package %q, but it could not %s it; the warnings below say why. The package is saved as installed, "+
			"not tainted, and DSM reports it %s. The next plan reads its run state from DSM and plans to %s it again.", p.ID, verb, status(q), verb))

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
	fail := func(summary, detail string) (dsmpkgcenter.CatalogEntry, string, bool) {
		diags.AddAttributeError(path.Root("name"), summary, detail)
		return dsmpkgcenter.CatalogEntry{}, "", false
	}

	if _, exists, err := dsmpkgcenter.Find(ctx, c, name); err != nil {
		kit.AddError(diags, "Reading DSM packages before install", err)
		return dsmpkgcenter.CatalogEntry{}, "", false
	} else if exists {
		return fail("Package is already installed",
			fmt.Sprintf("DSM already has package %q. The provider never adopts an installed package; import it with an import block instead.", name))
	}

	entry, found, err := dsmpkgcenter.FindInCatalog(ctx, c, name, false)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading Package Center's catalogue", err)
		return entry, "", false
	case !found:
		return fail("Package is not in the catalogue",
			fmt.Sprintf("Package Center's catalogue for this DSM has no package %q. Package ids are case-sensitive; the "+
				"synology_package_catalog data source lists them.", name))
	case entry.Paid:
		return fail("Paid packages are not installed", fmt.Sprintf("Package %q is not free; buy and install it in Package Center, then import it.", name))
	case entry.Source == nil || *entry.Source != "syno":
		return fail("Package is not from Synology", fmt.Sprintf("Package %q does not come from Synology's catalogue; the provider installs only those.", name))
	case !entry.QuickInstall:
		return fail("Package needs the installation wizard",
			fmt.Sprintf("Package %q is installed through Package Center's installation wizard, which the provider does not run. Install it "+
				"in Package Center, then import it.", name))
	}

	eula, err := dsmpkgcenter.Eula(ctx, c, name)
	if err != nil {
		kit.AddError(diags, "Reading the package's licence agreement", err)
		return entry, "", false
	}

	if eula.Has {
		return fail("Package has a licence agreement",
			fmt.Sprintf("Package %q has a licence agreement, which the provider does not accept for you. Install it in Package Center, "+
				"which shows the agreement, then import it.", name))
	}

	queue, err := dsmpkgcenter.InstallQueue(ctx, c, entry)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading what installing the package takes", err)
		return entry, "", false
	case len(queue.Conflicts) > 0:
		return fail("Package conflicts with an installed package",
			fmt.Sprintf("DSM cannot install %q next to installed packages: %s.", name, conflictText(queue.Conflicts)))
	case len(queue.Missing)+len(queue.Broken)+len(queue.Paused) > 0:
		return fail("DSM cannot install the package",
			fmt.Sprintf("Installing %q needs packages DSM cannot install now: %s.", name, strings.Join(slices.Concat(queue.Missing, queue.Broken, queue.Paused), ", ")))
	case len(queue.Packages) != 1 || queue.Packages[0] != name:
		others := slices.DeleteFunc(slices.Clone(queue.Packages), func(id string) bool { return id == name })

		return fail("Package needs other packages",
			fmt.Sprintf("Installing %q also installs %s. Declare each as its own synology_package resource and add them to this "+
				"resource's depends_on, so Terraform manages every package it installs.", name, strings.Join(others, ", ")))
	}

	env, err := dsmpkgcenter.CheckEnvironment(ctx, c, entry)

	switch {
	case err != nil:
		kit.AddError(diags, "Checking Package Center before install", err)
		return entry, "", false
	case env.Occupied:
		diags.AddError("Package Center is busy", "Package Center is running another operation. Retry once it has finished.")
		return entry, "", false
	}

	volume := plan.Volume.ValueString()

	switch {
	case known(plan.Volume) && !slices.Contains(env.Volumes, volume):
		diags.AddAttributeError(path.Root("volume"), "Volume cannot hold packages",
			fmt.Sprintf("DSM does not offer %s for packages; it offers %s.", volume, volumesText(env.Volumes)))
		return entry, "", false
	case known(plan.Volume):
	case len(env.Volumes) == 1:
		volume = env.Volumes[0]
	default:
		diags.AddAttributeError(path.Root("volume"), "Choose a volume",
			fmt.Sprintf("DSM offers %s for packages; set volume to one of them.", volumesText(env.Volumes)))
		return entry, "", false
	}

	if err := dsmpkgcenter.Feasible(ctx, c, dsmpkgcenter.CheckInstall, name); err != nil {
		kit.AddError(diags, "Checking whether DSM can install the package", feasibility(err, name, "install"))
		return entry, "", false
	}

	return entry, volume, true
}

// waitInstalled follows an install until DSM lists the package and is no
// longer working on it, and returns it with the failure the task reported,
// if any. task is "" when the install's reply was lost. A task that failed
// and left no package is the error.
func (r *packageResource) waitInstalled(ctx context.Context, c *client.Client, name, task string) (dsmpkgcenter.Package, *kit.Problem, error) {
	var (
		last     dsmpkgcenter.Package
		finished = task == ""
		failed   *kit.Problem
	)

	done, err := kit.Converge(ctx, r.data.Budget(installBudget), func(ctx context.Context) (bool, error) {
		if !finished {
			s, err := dsmpkgcenter.Status(ctx, c, task)
			if err != nil {
				return false, err
			}

			finished = s.Finished
			if s.Finished && s.Success != nil && !*s.Success {
				failed = taskError(name, s.Code)
			}
		}

		p, found, err := dsmpkgcenter.Find(ctx, c, name)
		if err != nil {
			return false, err
		}

		last = p

		switch {
		case failed != nil && !found:
			return true, nil
		case found && finished && !p.Busy():
			return true, nil
		}

		return false, nil
	})

	switch {
	case err != nil:
		return last, nil, err
	case failed != nil && last.ID == "":
		return last, nil, failed
	case !done && last.ID == "":
		return last, nil, kit.Problemf("DSM does not list package %q; see Package Center", name)
	case !done:
		return last, nil, kit.Problemf("DSM still reports package %q %s; retry once Package Center has finished", name, status(last))
	}

	return last, failed, nil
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
	if state.DeletionProtection.IsNull() || state.DeletionProtection.IsUnknown() {
		state.DeletionProtection = types.BoolValue(true)
	}

	state.Running = types.BoolValue(p.Running())

	r.save(ctx, &resp.State, resp.Identity, state, p, &resp.Diagnostics)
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

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	name := state.Name.ValueString()

	defer dsm.Serialize(c, lockKey)()

	p, ok := r.current(ctx, c, name, "update", &resp.Diagnostics)
	if !ok {
		return
	}

	// Only a configured running is acted on: unset, the plan carries the
	// state's value, and DSM may have started or stopped the package since.
	if want := config.Running; !want.IsUnknown() && !want.IsNull() && p.Running() != want.ValueBool() {
		q, ok := r.setRunning(ctx, c, p, want.ValueBool(), &resp.Diagnostics)
		if !ok {
			return
		}

		p = q
	}

	r.save(ctx, &resp.State, resp.Identity, plan, p, &resp.Diagnostics)
}

func (r *packageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state packageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool() {
		resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(kind, name))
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

	defer dsm.Serialize(c, lockKey)()

	p, found, err := dsmpkgcenter.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading DSM package before uninstall", err)
		return
	case !found:
		return
	case p.System():
		resp.Diagnostics.AddError("System packages are not uninstalled", systemDetail(name))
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

	if p, err = r.waitIdle(ctx, c, p); err != nil {
		kit.AddError(&resp.Diagnostics, "Waiting for DSM package", err)
		return
	}

	if !r.alone(ctx, c, p, dsmpkgcenter.OperationUninstall, &resp.Diagnostics) {
		return
	}

	if err := dsmpkgcenter.Feasible(ctx, c, dsmpkgcenter.CheckUninstall, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Checking whether DSM can uninstall the package", feasibility(err, name, "uninstall"))
		return
	}

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Uninstalling DSM package",
		Err:     dsmpkgcenter.Uninstall(ctx, c, p),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmpkgcenter.Find(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmpkgcenter.CodeNotInstalled },
		NotStored:   fmt.Sprintf("DSM still lists package %q.", name),
	})
	if ok {
		c.ReloadAPIs(ctx)
	}
}

func (r *packageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("name"), path.Root("name"), req, resp)
}

// current reads the package before a change and refuses one that is gone.
func (r *packageResource) current(ctx context.Context, c *client.Client, name, op string, diags *diag.Diagnostics) (dsmpkgcenter.Package, bool) {
	p, found, err := dsmpkgcenter.Find(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM package before "+op, err)
	case !found:
		diags.AddError("Package is missing on DSM", fmt.Sprintf("DSM no longer lists package %q. Refresh to see what Terraform plans next.", name))
	default:
		q, err := r.waitIdle(ctx, c, p)
		if err != nil {
			kit.AddError(diags, "Waiting for DSM package", err)
			return p, false
		}

		return q, true
	}

	return dsmpkgcenter.Package{}, false
}

// waitIdle waits while DSM works on the package, such as an install someone
// started in Package Center.
func (r *packageResource) waitIdle(ctx context.Context, c *client.Client, p dsmpkgcenter.Package) (dsmpkgcenter.Package, error) {
	if !p.Busy() {
		return p, nil
	}

	current := p

	done, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		q, found, err := dsmpkgcenter.Find(ctx, c, p.ID)
		if err != nil || !found {
			return false, err
		}

		current = q

		return !q.Busy(), nil
	})

	switch {
	case err != nil:
		return current, err
	case !done:
		return current, kit.Problemf("DSM still reports package %q %s; retry once Package Center has finished", p.ID, status(current))
	}

	return current, nil
}

// alone checks that an operation on p touches no other package.
func (r *packageResource) alone(ctx context.Context, c *client.Client, p dsmpkgcenter.Package, operation string, diags *diag.Diagnostics) bool {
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

// setRunning starts or stops p and waits until DSM shows it.
func (r *packageResource) setRunning(ctx context.Context, c *client.Client, p dsmpkgcenter.Package, run bool, diags *diag.Diagnostics) (dsmpkgcenter.Package, bool) {
	if p.Startable == nil || !*p.Startable {
		diags.AddAttributeError(path.Root("running"), "Package cannot be started or stopped", notStartableDetail(p.ID))
		return p, false
	}

	operation, check, send, want := dsmpkgcenter.OperationStop, dsmpkgcenter.CheckStop, dsmpkgcenter.Stop, dsmpkgcenter.StatusStopped
	if run {
		operation, check, send, want = dsmpkgcenter.OperationStart, dsmpkgcenter.CheckStart, dsmpkgcenter.Start, dsmpkgcenter.StatusRunning
	}

	if !r.alone(ctx, c, p, operation, diags) {
		return p, false
	}

	if err := dsmpkgcenter.Feasible(ctx, c, check, p.ID); err != nil {
		kit.AddError(diags, "Checking whether DSM can "+operation+" the package", feasibility(err, p.ID, operation))
		return p, false
	}

	current := p

	ok := kit.Settle(ctx, diags, kit.Write{
		Summary: map[bool]string{true: "Starting DSM package", false: "Stopping DSM package"}[run],
		Err:     send(ctx, c, p),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			q, found, err := dsmpkgcenter.Find(ctx, c, p.ID)
			if err != nil || !found {
				return false, err
			}

			current = q

			return q.StatusIs(want), nil
		},
		// Built before the read-back runs, so it names the state waited for
		// rather than a status DSM reported.
		NotStored: fmt.Sprintf("DSM answered, but did not report package %q %s within the wait; Package Center shows its status.",
			p.ID, map[bool]string{true: "running", false: "stopped"}[run]),
	})

	return current, ok
}

// save writes p to state and identity with m's configuration.
func (r *packageResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m packageResourceModel, p dsmpkgcenter.Package, diags *diag.Diagnostics) {
	m.ID = types.StringValue(p.ID)
	m.Name = types.StringValue(p.ID)
	m.DisplayName = types.StringValue(p.Name)
	m.Version = types.StringValue(p.Version)
	m.Status = types.StringPointerValue(p.Status)
	m.InstallType = types.StringValue("")
	m.Startable = types.BoolValue(p.Startable != nil && *p.Startable)

	if p.InstallType != nil {
		m.InstallType = types.StringValue(*p.InstallType)
	}

	m.Volume = types.StringNull()
	if v := p.Volume(); v != "" {
		m.Volume = types.StringValue(v)
	}

	if m.Running.IsUnknown() || m.Running.IsNull() {
		m.Running = types.BoolValue(p.Running())
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, packageIdentityModel{Name: types.StringValue(p.ID)})...)
	}
}

// feasibility words DSM's refusal of an operation.
func feasibility(err error, name, operation string) error {
	if client.ErrorCode(err) == dsmpkgcenter.CodeNotFeasible {
		return kit.Problemf("DSM's feasibility check refused to %s package %q. Package Center shows why when you %s it there.", operation, name, operation)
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

func status(p dsmpkgcenter.Package) string {
	if p.Status == nil {
		return "without a status"
	}

	return *p.Status
}

func known(v types.String) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func volumesText(volumes []string) string {
	if len(volumes) == 0 {
		return "no volume"
	}

	return strings.Join(volumes, ", ")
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

func systemDetail(name string) string {
	return fmt.Sprintf("Package %q is a system package, which DSM itself depends on. Remove it from Terraform with a removed block "+
		"(lifecycle { destroy = false }).", name)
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
