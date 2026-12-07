package certificate

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*bindingResource)(nil)
	_ resource.ResourceWithImportState    = (*bindingResource)(nil)
	_ resource.ResourceWithIdentity       = (*bindingResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*bindingResource)(nil)
	_ resource.ResourceWithValidateConfig = (*bindingResource)(nil)
)

// NewCertificateServiceBindingResource returns the
// synology_certificate_service_binding resource.
func NewCertificateServiceBindingResource() resource.Resource {
	return &bindingResource{}
}

type bindingResource struct {
	data *kit.ProviderData
}

type bindingModel struct {
	ID                    types.String `tfsdk:"id"`
	Subscriber            types.String `tfsdk:"subscriber"`
	Service               types.String `tfsdk:"service"`
	CertificateID         types.String `tfsdk:"certificate_id"`
	RestoreOnDestroy      types.Bool   `tfsdk:"restore_on_destroy"`
	OriginalCertificateID types.String `tfsdk:"original_certificate_id"`
	DisplayName           types.String `tfsdk:"display_name"`
}

type bindingIdentityModel struct {
	Subscriber types.String `tfsdk:"subscriber"`
	Service    types.String `tfsdk:"service"`
}

func (r *bindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_certificate_service_binding"
}

func (r *bindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		Description: "Which certificate serves one DSM service (Control Panel > Security > Certificate > Settings), such as a " +
			"reverse proxy rule (`ReverseProxy` and the rule's id) or FTPS (`smbftpd` and `ftpd`); every service is served by exactly " +
			"one certificate. The provider refuses, at plan time, DSM's own web service (`system` and `default`), whose certificate is " +
			"the one the provider connects to, and services DSM marks as not settable, and warns when a change moves the reverse proxy " +
			"rule for the host of the provider's endpoint, which the provider may connect through. " +
			"The warning uses the rule as DSM lists it at plan time, so a rule created in the same apply, or renamed to that host " +
			"in it, is not warned about; nor is the destroy half of a binding's replacement. Destroying the binding moves the service back " +
			"to the certificate it had before the first write (or the default certificate after an import, or when that was the " +
			"bound certificate itself), unless `restore_on_destroy` is false. Import with `<subscriber>/<service>`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<subscriber>/<service>`.",
				Computed:      true,
				PlanModifiers: keep,
			},
			"subscriber": schema.StringAttribute{
				Description:   "The service's subscriber, as `synology_certificates` lists it, such as `ReverseProxy`. Changing it replaces the binding.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"service": schema.StringAttribute{
				Description:   "The service, as `synology_certificates` lists it, such as a reverse proxy rule's id. Changing it replaces the binding.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"certificate_id": schema.StringAttribute{
				Description: "The certificate that serves the service, such as a `synology_certificate`'s `id`.",
				Required:    true,
			},
			"restore_on_destroy": schema.BoolAttribute{
				Description: "Whether destroying the binding moves the service back to `original_certificate_id`, or to the default " +
					"certificate when that is gone, unknown or the bound certificate itself. False leaves the service where it is, which " +
					"keeps its certificate from being deleted. Defaults to true.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(true),
			},
			"original_certificate_id": schema.StringAttribute{
				Description:   "The certificate the service had before the binding's first write; null after an import.",
				Computed:      true,
				PlanModifiers: keep,
			},
			"display_name": schema.StringAttribute{
				Description: "The service's name, as DSM shows it, such as a reverse proxy rule's source host; known after any change " +
					"of the binding, since the service can be renamed in the same apply.",
				Computed: true,
			},
		},
	}
}

func (r *bindingResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"subscriber": identityschema.StringAttribute{Description: "The service's subscriber.", RequiredForImport: true},
			"service":    identityschema.StringAttribute{Description: "The service.", RequiredForImport: true},
		},
	}
}

func (r *bindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

const dsmWebDetail = "system/default is DSM's own web interface and Web API: binding it changes the certificate DSM serves on the " +
	"HTTPS port the provider connects to, so the provider never does. Choose it in Control Panel > Security > Certificate > Settings."

func (r *bindingResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config bindingModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.Subscriber.ValueString() == dsmcertificate.DSMWebSubscriber && config.Service.ValueString() == dsmcertificate.DSMWebService {
		resp.Diagnostics.AddAttributeError(path.Root("service"), "DSM's own web service", dsmWebDetail)
	}
}

func (r *bindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil {
		return
	}

	if req.Plan.Raw.IsNull() {
		r.warnDestroyOnEndpoint(ctx, req, resp)
		return
	}

	var plan bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || (!req.State.Raw.IsNull() && req.Plan.Raw.Equal(req.State.Raw)) {
		return
	}

	if known(plan.Subscriber) && known(plan.Service) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), plan.Subscriber.ValueString()+"/"+plan.Service.ValueString())...)
	}

	certs, err := dsmcertificate.List(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	// A service still unknown, such as a rule created in this apply, is
	// checked again before the write.
	if known(plan.Subscriber) && known(plan.Service) {
		if s, under, found := dsmcertificate.FindService(certs, plan.Subscriber.ValueString(), plan.Service.ValueString()); found {
			if why := settable(s); why != "" {
				resp.Diagnostics.AddAttributeError(path.Root("service"), "Service cannot be bound", why)
			}

			// A certificate_id still unknown, such as a certificate created
			// in this apply, is another certificate too.
			if servesEndpoint(r.data.Client.Endpoint(), s) && (plan.CertificateID.IsUnknown() || plan.CertificateID.ValueString() != under.ID) {
				resp.Diagnostics.AddAttributeWarning(path.Root("certificate_id"), "Binding changes the certificate of the provider's host", endpointDetail(s))
			}
		} else if req.State.Raw.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("service"), "No such service", missingServiceDetail(certs, plan))
		}
	}

	if known(plan.CertificateID) {
		if _, found := findCert(certs, plan.CertificateID.ValueString()); !found {
			resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "No such certificate",
				fmt.Sprintf("DSM lists no certificate %s.", plan.CertificateID.ValueString()))
		}
	}
}

// warnDestroyOnEndpoint warns when destroying the binding moves a service
// that serves the provider's own host back to another certificate.
func (r *bindingResource) warnDestroyOnEndpoint(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state bindingModel
	if resp.Diagnostics.Append(req.State.Get(ctx, &state)...); resp.Diagnostics.HasError() || !state.RestoreOnDestroy.ValueBool() {
		return
	}

	s := dsmcertificate.Service{Subscriber: state.Subscriber.ValueString(), Service: state.Service.ValueString(), DisplayName: state.DisplayName.ValueString()}
	if !servesEndpoint(r.data.Client.Endpoint(), s) {
		return
	}

	// The destroy moves nothing when the service already sits on the
	// certificate it restores. When DSM cannot be read here, the warning
	// stays: the delete reads again.
	if certs, err := dsmcertificate.List(ctx, r.data.Client); err == nil {
		_, under, found := dsmcertificate.FindService(certs, s.Subscriber, s.Service)
		if to, ok := restoreTarget(certs, state); !found || (ok && to == under.ID) {
			return
		}
	}

	resp.Diagnostics.AddWarning("Destroying the binding changes the certificate of the provider's host", endpointDetail(s))
}

// restoreTarget is the certificate destroying the binding in state moves the
// service to: the original certificate, or the default one when that is gone,
// unknown or the bound certificate itself. A binding made while the service
// already sat on its certificate has that certificate as the original, and
// restoring it would keep the certificate in use. It returns false when the
// default is needed and DSM lists none.
func restoreTarget(certs []dsmcertificate.Certificate, state bindingModel) (string, bool) {
	to := state.OriginalCertificateID.ValueString()
	if to == state.CertificateID.ValueString() {
		to = ""
	}

	if _, found := findCert(certs, to); found {
		return to, true
	}

	def, ok := dsmcertificate.Default(certs)

	return def.ID, ok
}

// servesEndpoint reports whether s is a reverse proxy rule whose source host
// is the host of the provider's endpoint: moving it to another certificate
// changes the certificate the provider is served, if it reaches DSM through
// that rule.
func servesEndpoint(endpoint string, s dsmcertificate.Service) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || s.Subscriber != dsmcertificate.ReverseProxySubscriber {
		return false
	}

	return strings.EqualFold(strings.TrimSuffix(s.DisplayName, "."), strings.TrimSuffix(u.Hostname(), "."))
}

func endpointDetail(s dsmcertificate.Service) string {
	return fmt.Sprintf("Service %s is the reverse proxy rule for %s, the host the provider connects to. If the provider reaches DSM "+
		"through that rule, it is served the other certificate after this apply: make sure the provider still trusts it (a "+
		"certificate its system trusts, or insecure_skip_verify), or it can no longer connect.", s.Key(), s.DisplayName)
}

// settable returns why the provider will not move s, or "".
func settable(s dsmcertificate.Service) string {
	switch {
	case s.IsDSMWeb():
		return dsmWebDetail
	case s.UserSettable != nil && !*s.UserSettable:
		return fmt.Sprintf("DSM does not let the certificate of %s (%s) be chosen.", s.DisplayName, s.Key())
	}

	return ""
}

func missingServiceDetail(certs []dsmcertificate.Certificate, plan bindingModel) string {
	var keys []string

	for _, c := range certs {
		for _, s := range c.Services {
			if settable(s) == "" {
				keys = append(keys, s.Key())
			}
		}
	}

	return fmt.Sprintf("DSM lists no service %s/%s. Services it offers: %s.", plan.Subscriber.ValueString(), plan.Service.ValueString(), strings.Join(keys, ", "))
}

func findCert(certs []dsmcertificate.Certificate, id string) (dsmcertificate.Certificate, bool) {
	for _, c := range certs {
		if c.ID == id {
			return c, true
		}
	}

	return dsmcertificate.Certificate{}, false
}

// move binds s, now on certificate from, to certificate to, and reads until
// DSM shows it.
func (r *bindingResource) move(ctx context.Context, c *client.Client, s dsmcertificate.Service, from, to string, diags *diag.Diagnostics) bool {
	budget := r.data.Budget(readBackBudget)

	result, err := dsmcertificate.SetService(ctx, c, s, from, to)
	if err == nil {
		if err := waitRestart(ctx, r.data, result); err != nil {
			kit.AddError(diags, "Waiting for DSM's web server to restart", err)
			return false
		}
	}

	return kit.Settle(ctx, diags, kit.Write{
		Summary: "Binding the DSM certificate",
		Err:     err,
		Budget:  budget,
		Done: func(ctx context.Context) (bool, error) {
			certs, err := dsmcertificate.List(ctx, c)
			if err != nil {
				return false, err
			}

			_, under, found := dsmcertificate.FindService(certs, s.Subscriber, s.Service)

			return found && under.ID == to, nil
		},
		NotStored: fmt.Sprintf("Service %s is not listed under certificate %s.", s.Key(), to),
	})
}

// current finds the service and the certificate it is on, refusing one the
// provider does not move.
func (r *bindingResource) current(ctx context.Context, c *client.Client, m bindingModel, diags *diag.Diagnostics) ([]dsmcertificate.Certificate, dsmcertificate.Service, dsmcertificate.Certificate, bool) {
	certs, err := dsmcertificate.List(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM certificates", err)
		return nil, dsmcertificate.Service{}, dsmcertificate.Certificate{}, false
	}

	s, under, found := dsmcertificate.FindService(certs, m.Subscriber.ValueString(), m.Service.ValueString())
	if !found {
		diags.AddAttributeError(path.Root("service"), "No such service", missingServiceDetail(certs, m))
		return certs, s, under, false
	}

	if why := settable(s); why != "" {
		diags.AddAttributeError(path.Root("service"), "Service cannot be bound", why)
		return certs, s, under, false
	}

	return certs, s, under, true
}

func (r *bindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	to := plan.CertificateID.ValueString()

	certs, s, under, ok := r.current(ctx, c, plan, &resp.Diagnostics)
	if !ok {
		return
	}

	if _, found := findCert(certs, to); !found {
		resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "No such certificate", fmt.Sprintf("DSM lists no certificate %s.", to))
		return
	}

	plan.OriginalCertificateID = types.StringValue(under.ID)

	if under.ID != to && !r.move(ctx, c, s, under.ID, to, &resp.Diagnostics) {
		return
	}

	plan.CertificateID = types.StringValue(to)
	r.save(ctx, &resp.State, resp.Identity, plan, s, &resp.Diagnostics)
}

func (r *bindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state bindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	certs, err := dsmcertificate.List(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	s, under, found := dsmcertificate.FindService(certs, state.Subscriber.ValueString(), state.Service.ValueString())
	if !found {
		resp.Diagnostics.AddWarning("Certificate service is gone",
			fmt.Sprintf("DSM no longer lists service %s/%s, for example because its reverse proxy rule or package was removed; "+
				"the binding is removed from state.", state.Subscriber.ValueString(), state.Service.ValueString()))
		resp.State.RemoveResource(ctx)

		return
	}

	if state.RestoreOnDestroy.IsNull() {
		state.RestoreOnDestroy = types.BoolValue(true)
	}

	state.CertificateID = types.StringValue(under.ID)
	r.save(ctx, &resp.State, resp.Identity, state, s, &resp.Diagnostics)
}

func (r *bindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	to := plan.CertificateID.ValueString()

	certs, s, under, ok := r.current(ctx, c, state, &resp.Diagnostics)
	if !ok {
		return
	}

	if _, found := findCert(certs, to); !found {
		resp.Diagnostics.AddAttributeError(path.Root("certificate_id"), "No such certificate", fmt.Sprintf("DSM lists no certificate %s.", to))
		return
	}

	if under.ID != to && !r.move(ctx, c, s, under.ID, to, &resp.Diagnostics) {
		return
	}

	plan.OriginalCertificateID = state.OriginalCertificateID
	r.save(ctx, &resp.State, resp.Identity, plan, s, &resp.Diagnostics)
}

func (r *bindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state bindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	key := state.Subscriber.ValueString() + "/" + state.Service.ValueString()

	if !state.RestoreOnDestroy.ValueBool() {
		resp.Diagnostics.AddWarning("Certificate binding left in place",
			fmt.Sprintf("restore_on_destroy is false, so service %s stays on certificate %s. That certificate cannot be deleted while it "+
				"serves the service.", key, state.CertificateID.ValueString()))
		return
	}

	c := r.data.Client

	certs, err := dsmcertificate.List(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates before restoring the binding", err)
		return
	}

	s, under, found := dsmcertificate.FindService(certs, state.Subscriber.ValueString(), state.Service.ValueString())
	if !found {
		return
	}

	to, ok := restoreTarget(certs, state)
	if !ok {
		resp.Diagnostics.AddError("No certificate to restore the binding to",
			fmt.Sprintf("The original certificate of %s is gone and DSM lists no default certificate.", key))
		return
	}

	if why := settable(s); why != "" {
		resp.Diagnostics.AddError("Service cannot be bound", why)
		return
	}

	if under.ID != to {
		r.move(ctx, c, s, under.ID, to, &resp.Diagnostics)
	}
}

func (r *bindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	subscriber, service := "", ""

	if req.ID != "" {
		var ok bool
		if subscriber, service, ok = strings.Cut(req.ID, "/"); !ok || subscriber == "" || service == "" {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import a binding with <subscriber>/<service>, such as smbftpd/ftpd; got %q.", req.ID))
			return
		}
	} else if req.Identity != nil {
		var identity bindingIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		if resp.Diagnostics.HasError() {
			return
		}

		subscriber, service = identity.Subscriber.ValueString(), identity.Service.ValueString()
	}

	if subscriber == dsmcertificate.DSMWebSubscriber && service == dsmcertificate.DSMWebService {
		resp.Diagnostics.AddError("DSM's own web service", dsmWebDetail)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subscriber"), subscriber)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), service)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("restore_on_destroy"), true)...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, bindingIdentityModel{Subscriber: types.StringValue(subscriber), Service: types.StringValue(service)})...)
	}
}

func (r *bindingResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m bindingModel, s dsmcertificate.Service, diags *diag.Diagnostics) {
	m.ID = types.StringValue(s.Key())
	m.Subscriber = types.StringValue(s.Subscriber)
	m.Service = types.StringValue(s.Service)
	m.DisplayName = types.StringValue(s.DisplayName)

	if m.OriginalCertificateID.IsUnknown() {
		m.OriginalCertificateID = types.StringNull()
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, bindingIdentityModel{Subscriber: types.StringValue(s.Subscriber), Service: types.StringValue(s.Service)})...)
	}
}
