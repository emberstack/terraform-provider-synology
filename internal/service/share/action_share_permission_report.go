package share

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// reportBudget bounds how long the action waits for DSM to write a
// permission report.
const reportBudget = 30 * time.Minute

// stopTimeout bounds ending the report task, which the action also does once its
// own context has ended.
const stopTimeout = 30 * time.Second

var (
	_ action.ActionWithConfigure      = (*sharePermissionReportAction)(nil)
	_ action.ActionWithValidateConfig = (*sharePermissionReportAction)(nil)
)

// NewSharePermissionReportAction returns the synology_share_permission_report
// action.
func NewSharePermissionReportAction() action.Action {
	return &sharePermissionReportAction{}
}

type sharePermissionReportAction struct {
	data *kit.ProviderData
}

// permissionReportModel holds the shares as a list value: at validation the
// list, or a name in it, may be unknown until apply.
type permissionReportModel struct {
	Shares   types.List   `tfsdk:"shares"`
	SavePath types.String `tfsdk:"save_path"`
}

// names returns the shared folders the configuration names, in order; an
// element that is not a string reads as unknown.
func (m permissionReportModel) names() []types.String {
	out := make([]types.String, 0, len(m.Shares.Elements()))

	for _, element := range m.Shares.Elements() {
		v, ok := element.(types.String)
		if !ok {
			v = types.StringUnknown()
		}

		out = append(out, v)
	}

	return out
}

func (a *sharePermissionReportAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_permission_report"
}

func (a *sharePermissionReportAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Writes a permission report (Control Panel > Shared Folder > Action > Export permission report): a file listing " +
			"who may access every folder and file of the shared folders named, saved into a folder on DSM. It waits up to 30 minutes " +
			"for DSM to finish. DSM names the file. Needs Terraform 1.14 or later.",
		Attributes: map[string]schema.Attribute{
			"shares": schema.ListAttribute{
				Description: "Shared folders the report covers, each with everything in it.",
				ElementType: types.StringType,
				Required:    true,
			},
			"save_path": schema.StringAttribute{
				Description: "Folder the report is saved into, as a path that starts with its shared folder, such as `/reports` or `/reports/2026`.",
				Required:    true,
			},
		},
	}
}

func (a *sharePermissionReportAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	a.data = data
}

func (a *sharePermissionReportAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var config permissionReportModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	config.check(&resp.Diagnostics)
}

// check checks the values known so far. Invoke repeats it: a value unknown at
// validation is known only then.
func (m permissionReportModel) check(diags *diag.Diagnostics) {
	if kit.Known(m.Shares) && len(m.Shares.Elements()) == 0 {
		diags.AddAttributeError(path.Root("shares"), "No shared folders", "Name at least one shared folder for the report.")
	}

	for i, s := range m.names() {
		if kit.Known(s) && (s.ValueString() == "" || strings.ContainsAny(s.ValueString(), "/\\")) {
			diags.AddAttributeError(path.Root("shares").AtListIndex(i), "Invalid shared folder name",
				"Name a shared folder, without slashes.")
		}
	}

	if v := m.SavePath; !v.IsUnknown() {
		if why := client.CheckNASPath(v.ValueString()); why != "" {
			diags.AddAttributeError(path.Root("save_path"), "Invalid save path", "save_path "+why+".")
		}
	}
}

func (a *sharePermissionReportAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var config permissionReportModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.check(&resp.Diagnostics); resp.Diagnostics.HasError() {
		return
	}

	c, savePath := a.data.Client, config.SavePath.ValueString()

	shares, err := dsmshare.List(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folders", err)
		return
	}

	volumes := map[string]string{}
	for _, s := range shares {
		if s.Name != nil && s.Volume != nil {
			volumes[*s.Name] = *s.Volume
		}
	}

	folders := make([]string, 0, len(config.Shares.Elements()))
	for i, s := range config.names() {
		volume, ok := volumes[s.ValueString()]
		if !ok {
			resp.Diagnostics.AddAttributeError(path.Root("shares").AtListIndex(i), "No such shared folder",
				fmt.Sprintf("DSM lists no shared folder named %q.", s.ValueString()))

			continue
		}

		// "/*" selects the shared folder with everything in it, as DSM's
		// dialog sends a checked folder.
		folders = append(folders, volume+"/"+s.ValueString()+"/*")
	}

	saveShare := client.NASPathSegments(savePath)[0]
	if _, ok := volumes[saveShare]; !ok {
		resp.Diagnostics.AddAttributeError(path.Root("save_path"), "No such shared folder",
			fmt.Sprintf("save_path names shared folder %q, which DSM does not list.", saveShare))
	}

	if resp.Diagnostics.HasError() {
		return
	}

	// DSM takes the save folder as a path on the volume, as its folder
	// chooser gives it.
	task, err := dsmshare.ExportReport(ctx, c, folders, volumes[saveShare]+savePath, saveShare)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Starting DSM permission report", err)
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "DSM is writing the permission report into " + savePath})

	var state dsmshare.ReportState

	done, err := kit.Converge(ctx, a.data.Budget(reportBudget), func(ctx context.Context) (bool, error) {
		s, err := dsmshare.ReportStatus(ctx, c, task.ID)
		state = s

		return s.Done, err
	})

	// DSM's dialog ends the task once the report is written, and to cancel it.
	// The action's own context may be the one that ended.
	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()

	stopErr := dsmshare.StopReport(stopCtx, c, task)

	switch {
	case client.ErrorCode(err) == dsmshare.CodeReportFailed:
		kit.AddError(&resp.Diagnostics, "DSM could not write the permission report", err)
	case err != nil:
		kit.AddError(&resp.Diagnostics, "Reading the state of DSM's permission report", err)
	case !done && stopErr != nil:
		resp.Diagnostics.AddError("DSM did not finish the permission report",
			fmt.Sprintf("DSM was still writing the report after %s, and the provider could not stop it: it may go on in the background.", reportBudget))
	case !done:
		resp.Diagnostics.AddError("DSM did not finish the permission report",
			fmt.Sprintf("DSM was still writing the report after %s, so the provider stopped it.", reportBudget))
	case !state.Written:
		resp.Diagnostics.AddError("DSM could not write the permission report", "DSM ended the report task without reporting success.")
	default:
		resp.SendProgress(action.InvokeProgressEvent{Message: "Permission report saved into " + savePath})
	}

	if stopErr != nil {
		kit.AddWarning(&resp.Diagnostics, "Ending DSM permission report task", stopErr)
	}
}
