// Package speedlimit holds synology_speed_limit and
// synology_speed_limit_service: speed limits of local users and groups per
// file service, and each service's own switch.
package speedlimit

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmspeedlimit "github.com/emberstack/terraform-provider-synology/internal/dsm/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/principal"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// maxRate is the largest limit DSM can hold, in KB/s: it refuses 2^31.
const maxRate = 1<<31 - 1

var schedulePattern = regexp.MustCompile(`^[0-2]{168}$`)

var (
	_ resource.ResourceWithConfigure      = (*speedLimitResource)(nil)
	_ resource.ResourceWithImportState    = (*speedLimitResource)(nil)
	_ resource.ResourceWithIdentity       = (*speedLimitResource)(nil)
	_ resource.ResourceWithValidateConfig = (*speedLimitResource)(nil)
)

// NewSpeedLimitResource returns the synology_speed_limit resource.
func NewSpeedLimitResource() resource.Resource {
	return &speedLimitResource{}
}

type speedLimitResource struct {
	data *kit.ProviderData
}

type speedLimitResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	PrincipalType      types.String `tfsdk:"principal_type"`
	Name               types.String `tfsdk:"name"`
	Service            types.String `tfsdk:"service"`
	Policy             types.String `tfsdk:"policy"`
	UploadKBps         types.Int64  `tfsdk:"upload_kbps"`
	DownloadKBps       types.Int64  `tfsdk:"download_kbps"`
	CustomUploadKBps   types.Int64  `tfsdk:"custom_upload_kbps"`
	CustomDownloadKBps types.Int64  `tfsdk:"custom_download_kbps"`
	Schedule           types.String `tfsdk:"schedule"`
	PrincipalID        types.Int64  `tfsdk:"principal_id"`
}

type speedLimitIdentityModel struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	Name          types.String `tfsdk:"name"`
	Service       types.String `tfsdk:"service"`
}

// The principal types and the owner types DSM keys limits by.
var ownerTypes = map[string]string{principal.TypeUser: dsmspeedlimit.OwnerUser, principal.TypeGroup: dsmspeedlimit.OwnerGroup}

func (r *speedLimitResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_speed_limit"
}

func (r *speedLimitResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The speed limit of one local user or group for one file service (Control Panel > User & Group > Speed Limit). " +
			"A limit applies only while the service's own speed-limit switch is on (`synology_speed_limit_service`). " +
			"Creating refuses a principal that already has an enabled or scheduled limit for the service (import it instead). " +
			"Destroying the resource leaves the limit `disabled` with every rate 0 and DSM's default schedule, because DSM " +
			"cannot return a limit to never set. DSM drops the limits of a deleted principal, so the resource is bound to the " +
			"principal's ID (`principal_id`), not only its name.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<principal_type>:<name>:<service>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"principal_type": schema.StringAttribute{
				Description:   "`user` or `group`.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				Description:   "The local user or group, which must exist.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"service": schema.StringAttribute{
				Description:   "The file service: `FileStation`, `FTP` (FTP, FTPS and SFTP) or `NetworkBackup` (rsync).",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"policy": schema.StringAttribute{
				Description: "`enabled` applies `upload_kbps` and `download_kbps` at all times; `scheduled` applies the pair `schedule` " +
					"chooses for each hour; `disabled` keeps the values without applying them.",
				Required: true,
			},
			"upload_kbps":          rateAttribute("Upload limit for `enabled`, and in the first pair of `scheduled`"),
			"download_kbps":        rateAttribute("Download limit for `enabled`, and in the first pair of `scheduled`"),
			"custom_upload_kbps":   rateAttribute("Upload limit in the second pair `scheduled` can choose"),
			"custom_download_kbps": rateAttribute("Download limit in the second pair `scheduled` can choose"),
			"schedule": schema.StringAttribute{
				Description: "For `scheduled`: 168 digits, one per hour of the week, as DSM's schedule editor stores them; each " +
					"chooses which pair of limits applies in that hour. Defaults to DSM's own default, 168 times `1`.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(dsmspeedlimit.DefaultSchedule),
			},
			"principal_id": principal.IDAttribute("limit"),
		},
	}
}

// rateAttribute is one of the four rates. Their names end in kbps, but DSM
// counts kilobytes; the names are in released state, so the description says it.
func rateAttribute(what string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Description: what + ", in kilobytes per second (KB/s), not kilobits. 0 means no limit. Defaults to 0.",
		Optional:    true,
		Computed:    true,
		Default:     int64default.StaticInt64(0),
	}
}

func (r *speedLimitResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"principal_type": identityschema.StringAttribute{Description: "`user` or `group`.", RequiredForImport: true},
			"name":           identityschema.StringAttribute{Description: "The local user or group.", RequiredForImport: true},
			"service":        identityschema.StringAttribute{Description: "The file service.", RequiredForImport: true},
		},
	}
}

func (r *speedLimitResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *speedLimitResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config speedLimitResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	kit.CheckOneOf(&resp.Diagnostics, path.Root("principal_type"), kit.StringPtr(config.PrincipalType), principal.TypeUser, principal.TypeGroup)
	kit.CheckOneOf(&resp.Diagnostics, path.Root("service"), kit.StringPtr(config.Service), dsmspeedlimit.Protocols...)
	// DSM answers success for another policy and does not store the limit.
	kit.CheckOneOf(&resp.Diagnostics, path.Root("policy"), kit.StringPtr(config.Policy), dsmspeedlimit.PolicyEnabled, dsmspeedlimit.PolicyScheduled, dsmspeedlimit.PolicyDisabled)

	for _, rate := range []struct {
		attribute string
		value     types.Int64
	}{
		{"upload_kbps", config.UploadKBps},
		{"download_kbps", config.DownloadKBps},
		{"custom_upload_kbps", config.CustomUploadKBps},
		{"custom_download_kbps", config.CustomDownloadKBps},
	} {
		attribute := rate.attribute
		if !kit.Known(rate.value) {
			continue
		}

		if n := rate.value.ValueInt64(); n < 0 || n > maxRate {
			resp.Diagnostics.AddAttributeError(path.Root(attribute), "Invalid "+attribute,
				fmt.Sprintf("%s must be from 0 to %d KB/s; got %d.", attribute, maxRate, n))
		}
	}

	if v := config.Schedule; kit.Known(v) && !schedulePattern.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(path.Root("schedule"), "Invalid schedule",
			"schedule must be 168 digits from 0 to 2, one per hour of the week.")
	}
}

// readLimit reads the principal's ID and its limit for the service, and
// found=false when the principal is gone.
func readLimit(ctx context.Context, c *client.Client, typ, name, service string) (dsmspeedlimit.Limit, int64, bool, error) {
	id, found, err := principal.FindID(ctx, c, typ, name)
	if err != nil || !found {
		return dsmspeedlimit.Limit{}, 0, false, err
	}

	l, listed, err := dsmspeedlimit.Find(ctx, c, ownerTypes[typ], name, service)
	if err != nil {
		return dsmspeedlimit.Limit{}, 0, false, err
	}

	if !listed {
		return dsmspeedlimit.Limit{}, 0, false, &client.UnexpectedReplyError{API: dsmspeedlimit.MethodGet.API, Method: dsmspeedlimit.MethodGet.Name, What: "DSM lists no limit for the service"}
	}

	return l, id, true, nil
}

func limitFrom(m speedLimitResourceModel) dsmspeedlimit.Limit {
	return dsmspeedlimit.Limit{
		Name:           m.Name.ValueString(),
		OwnerType:      ownerTypes[m.PrincipalType.ValueString()],
		Protocol:       m.Service.ValueString(),
		Policy:         m.Policy.ValueString(),
		Upload:         m.UploadKBps.ValueInt64(),
		Download:       m.DownloadKBps.ValueInt64(),
		CustomUpload:   m.CustomUploadKBps.ValueInt64(),
		CustomDownload: m.CustomDownloadKBps.ValueInt64(),
		Schedule:       m.Schedule.ValueString(),
	}
}

func (r *speedLimitResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan speedLimitResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name, service := plan.PrincipalType.ValueString(), plan.Name.ValueString(), plan.Service.ValueString()

	c := r.data.Client

	have, id, found, err := readLimit(ctx, c, typ, name, service)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM speed limit before create", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such "+typ, fmt.Sprintf("DSM has no local %s named exactly %q.", typ, name))
		return
	}

	// Never adopt a limit that applies; a disabled one applies nothing.
	if have.Policy == dsmspeedlimit.PolicyEnabled || have.Policy == dsmspeedlimit.PolicyScheduled {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Speed limit already set",
			fmt.Sprintf("The %s %q already has a %s %s limit. The provider never adopts one; import it with an import block instead.", typ, name, have.Policy, service))
		return
	}

	last := r.write(ctx, typ, have, limitFrom(plan), "Setting DSM speed limit", &resp.Diagnostics)
	if last.Policy != dsmspeedlimit.PolicyNone {
		setLimitState(ctx, &resp.State, resp.Identity, typ, id, last, &resp.Diagnostics)
	}
}

func (r *speedLimitResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state speedLimitResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name, service := state.PrincipalType.ValueString(), state.Name.ValueString(), state.Service.ValueString()

	have, id, found, err := readLimit(ctx, r.data.Client, typ, name, service)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM speed limit", err)
		return
	}

	p := principal.Principal{Type: typ, Name: name, ID: id}
	replaced := found && p.Replaced(state.PrincipalID)

	if replaced {
		resp.Diagnostics.Append(p.ForgottenWarning(state.PrincipalID, service+" speed limit"))
	}

	if !found || replaced || have.Policy == dsmspeedlimit.PolicyNone {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, speedLimitIdentityModel{PrincipalType: state.PrincipalType, Name: state.Name, Service: state.Service})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	setLimitState(ctx, &resp.State, resp.Identity, typ, id, have, &resp.Diagnostics)
}

func (r *speedLimitResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state speedLimitResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	typ, name, service := state.PrincipalType.ValueString(), state.Name.ValueString(), state.Service.ValueString()

	have, id, found, err := readLimit(ctx, r.data.Client, typ, name, service)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM speed limit before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Principal was deleted outside Terraform", fmt.Sprintf("DSM has no local %s named %q any more.", typ, name))
		return
	}

	if p := (principal.Principal{Type: typ, Name: name, ID: id}); p.Replaced(state.PrincipalID) {
		resp.Diagnostics.Append(p.ChangedAfterPlanError(state.PrincipalID, service+" speed limit"))
		return
	}

	last := r.write(ctx, typ, have, limitFrom(plan), "Updating DSM speed limit", &resp.Diagnostics)
	if last.Policy != dsmspeedlimit.PolicyNone {
		setLimitState(ctx, &resp.State, resp.Identity, typ, id, last, &resp.Diagnostics)
	}
}

// write sets the whole row and reads it back. It returns the limit last read,
// also after a failed write: that is what state takes, unless DSM still has none.
func (r *speedLimitResource) write(ctx context.Context, typ string, have, want dsmspeedlimit.Limit, summary string, diags *diag.Diagnostics) dsmspeedlimit.Limit {
	c := r.data.Client
	last := have

	if have != want {
		kit.Settle(ctx, diags, kit.Write{
			Summary: summary,
			Err:     dsmspeedlimit.Set(ctx, c, want),
			Budget:  r.data.Budget(readBackBudget),
			Done: func(ctx context.Context) (bool, error) {
				l, _, found, err := readLimit(ctx, c, typ, want.Name, want.Protocol)
				if err != nil || !found {
					return false, err
				}

				last = l

				return l == want, nil
			},
			NotStored: fmt.Sprintf("The %s limit of %q reads back differently from the configuration.", want.Protocol, want.Name),
		})
	}

	return last
}

func (r *speedLimitResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state speedLimitResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	typ, name, service := state.PrincipalType.ValueString(), state.Name.ValueString(), state.Service.ValueString()
	c := r.data.Client

	have, id, found, err := readLimit(ctx, c, typ, name, service)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM speed limit before delete", err)
		return
	}

	// DSM drops a deleted principal's limits: those of one created again
	// under the name are someone else's.
	if p := (principal.Principal{Type: typ, Name: name, ID: id}); found && p.Replaced(state.PrincipalID) {
		resp.Diagnostics.Append(p.LeftAloneWarning(state.PrincipalID, service+" speed limit"))
		return
	}

	// One never set has none.
	if !found || have.Policy == dsmspeedlimit.PolicyNone {
		return
	}

	// DSM cannot return a limit to "notexist": off, with no values, is the
	// closest.
	off := dsmspeedlimit.Limit{Name: name, OwnerType: ownerTypes[typ], Protocol: service, Policy: dsmspeedlimit.PolicyDisabled, Schedule: dsmspeedlimit.DefaultSchedule}
	if have == off {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Turning DSM speed limit off",
		Err:     dsmspeedlimit.Set(ctx, c, off),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			l, _, found, err := readLimit(ctx, c, typ, name, service)
			return err == nil && (!found || l == off), err
		},
		NotStored: fmt.Sprintf("The %s limit of %q is still on.", service, name),
	})
}

func (r *speedLimitResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	var typ, name, service string

	if req.ID != "" {
		parts := strings.Split(req.ID, ":")
		if len(parts) != 3 {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("The import ID is <principal_type>:<name>:<service>, such as user:alice:FTP; got %q.", req.ID))
			return
		}

		typ, name, service = parts[0], parts[1], parts[2]
	} else if req.Identity != nil {
		var identity speedLimitIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}

		typ, name, service = identity.PrincipalType.ValueString(), identity.Name.ValueString(), identity.Service.ValueString()
	}

	if !principal.ValidType(typ) || name == "" || !slices.Contains(dsmspeedlimit.Protocols, service) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("principal_type must be user or group, name the user or group, and service one of %s; got %q, %q and %q.",
				strings.Join(dsmspeedlimit.Protocols, ", "), typ, name, service))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("principal_type"), types.StringValue(typ))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("name"), types.StringValue(name))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), types.StringValue(service))...)
}

func setLimitState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, typ string, id int64, l dsmspeedlimit.Limit, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, speedLimitResourceModel{
		ID:                 types.StringValue(typ + ":" + l.Name + ":" + l.Protocol),
		PrincipalType:      types.StringValue(typ),
		Name:               types.StringValue(l.Name),
		Service:            types.StringValue(l.Protocol),
		Policy:             types.StringValue(l.Policy),
		UploadKBps:         types.Int64Value(l.Upload),
		DownloadKBps:       types.Int64Value(l.Download),
		CustomUploadKBps:   types.Int64Value(l.CustomUpload),
		CustomDownloadKBps: types.Int64Value(l.CustomDownload),
		Schedule:           types.StringValue(l.Schedule),
		PrincipalID:        types.Int64Value(id),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, speedLimitIdentityModel{
			PrincipalType: types.StringValue(typ), Name: types.StringValue(l.Name), Service: types.StringValue(l.Protocol),
		})...)
	}
}
