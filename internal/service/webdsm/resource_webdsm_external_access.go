// Package webdsm holds synology_webdsm_external_access: the address DSM
// advertises in the links it generates.
package webdsm

import (
	"context"
	"net/netip"
	"regexp"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmwebdsm "github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show the
// external access address.
const readBackBudget = 30 * time.Second

// group is the resource's import ID.
const group = "dsm_external_access"

var hostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

var (
	_ resource.ResourceWithConfigure      = (*externalAccessResource)(nil)
	_ resource.ResourceWithImportState    = (*externalAccessResource)(nil)
	_ resource.ResourceWithIdentity       = (*externalAccessResource)(nil)
	_ resource.ResourceWithValidateConfig = (*externalAccessResource)(nil)
)

// NewWebDSMExternalAccessResource returns the synology_webdsm_external_access
// resource.
func NewWebDSMExternalAccessResource() resource.Resource {
	return &externalAccessResource{}
}

type externalAccessResource struct {
	data *kit.ProviderData
}

type externalAccessModel struct {
	ID        types.String `tfsdk:"id"`
	Hostname  types.String `tfsdk:"hostname"`
	HTTPPort  types.Int64  `tfsdk:"http_port"`
	HTTPSPort types.Int64  `tfsdk:"https_port"`
}

func (r *externalAccessResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_webdsm_external_access"
}

func (r *externalAccessResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The address DSM puts in the links it generates, such as sharing links and notification e-mails (Control Panel > " +
			"External Access > Advanced). It changes only those links: it opens no port, changes no port DSM listens on, and restarts " +
			"nothing. " + kit.SettingsDescription(group),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(group),
			"hostname": schema.StringAttribute{
				Description:   "Host name or IP address, up to 255 characters, such as `nas.example.com`. An empty string clears it.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{kit.KeepUnset()},
			},
			"http_port": schema.Int64Attribute{
				Description:   "HTTP port in the links, 1-65535; 0 clears it, and is what state shows when none is set.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
			"https_port": schema.Int64Attribute{
				Description:   "HTTPS port in the links, 1-65535, different from `http_port`; 0 clears it, and is what state shows when none is set.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
		},
	}
}

func (r *externalAccessResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(group)
}

func (r *externalAccessResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

func (r *externalAccessResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config externalAccessModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Hostname; known(v) && v.ValueString() != "" {
		host := v.ValueString()
		if _, err := netip.ParseAddr(host); err != nil && (len(host) > 255 || !hostPattern.MatchString(host)) {
			resp.Diagnostics.AddAttributeError(path.Root("hostname"), "Invalid host name",
				"Set hostname to a host name or IP address of up to 255 characters, or to \"\" to clear it.")
		}
	}

	for name, v := range map[string]types.Int64{"http_port": config.HTTPPort, "https_port": config.HTTPSPort} {
		if known(v) && (v.ValueInt64() < 0 || v.ValueInt64() > 65535) {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid port", name+" must be 1-65535, or 0 to clear it.")
		}
	}

	if known(config.HTTPPort) && known(config.HTTPSPort) && config.HTTPPort.ValueInt64() != 0 && config.HTTPPort.Equal(config.HTTPSPort) {
		resp.Diagnostics.AddAttributeError(path.Root("https_port"), "Ports are equal", "DSM refuses the same port for HTTP and HTTPS.")
	}
}

func port(p *int64) int64 {
	if p == nil {
		return 0
	}

	return *p
}

func toModel(e dsmwebdsm.External) externalAccessModel {
	return externalAccessModel{
		ID:        types.StringValue(group),
		Hostname:  types.StringValue(e.Hostname),
		HTTPPort:  types.Int64Value(port(e.HTTPPort)),
		HTTPSPort: types.Int64Value(port(e.HTTPSPort)),
	}
}

// merged returns current with the configured settings over it.
func merged(current dsmwebdsm.External, config externalAccessModel) dsmwebdsm.External {
	out := current

	if !config.Hostname.IsNull() {
		out.Hostname = config.Hostname.ValueString()
	}

	set := func(v types.Int64, p **int64) {
		if v.IsNull() {
			return
		}

		*p = nil
		if n := v.ValueInt64(); n != 0 {
			*p = &n
		}
	}

	set(config.HTTPPort, &out.HTTPPort)
	set(config.HTTPSPort, &out.HTTPSPort)

	return out
}

func same(a, b dsmwebdsm.External) bool {
	return a.Hostname == b.Hostname && port(a.HTTPPort) == port(b.HTTPPort) && port(a.HTTPSPort) == port(b.HTTPSPort)
}

func (r *externalAccessResource) apply(ctx context.Context, config externalAccessModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client

	external, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmwebdsm.External]{
		Kind:   "external access address",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, "SYNO.Core.Web.DSM.External.resource") },
		Read:   func(ctx context.Context) (dsmwebdsm.External, error) { return dsmwebdsm.GetExternal(ctx, c) },
		Write: func(ctx context.Context, current dsmwebdsm.External) (bool, error) {
			want := merged(current, config)
			if same(current, want) {
				return false, nil
			}

			return true, dsmwebdsm.SetExternal(ctx, c, want)
		},
		Shows: func(e dsmwebdsm.External) bool { return same(e, merged(e, config)) },
	})
	if !ok {
		return
	}

	diags.Append(state.Set(ctx, toModel(external))...)
	kit.SetSettingsIdentity(ctx, identity, group, diags)
}

func (r *externalAccessResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config externalAccessModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *externalAccessResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	external, err := dsmwebdsm.GetExternal(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM external access address", err)
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, toModel(external))...)
	kit.SetSettingsIdentity(ctx, resp.Identity, group, &resp.Diagnostics)
}

func (r *externalAccessResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config externalAccessModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's external access address as it is.
func (r *externalAccessResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *externalAccessResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, group, req, resp)
}
