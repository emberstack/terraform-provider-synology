package certificate

import (
	"context"
	"fmt"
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

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure   = (*certificateServiceBindingResource)(nil)
	_ resource.ResourceWithImportState = (*certificateServiceBindingResource)(nil)
	_ resource.ResourceWithIdentity    = (*certificateServiceBindingResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*certificateServiceBindingResource)(nil)
)

// NewCertificateServiceBindingResource returns the
// synology_certificate_service_binding resource.
func NewCertificateServiceBindingResource() resource.Resource {
	return &certificateServiceBindingResource{}
}

type certificateServiceBindingResource struct {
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

func (r *certificateServiceBindingResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_certificate_service_binding"
}

func (r *certificateServiceBindingResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	keep := []planmodifier.String{stringplanmodifier.UseStateForUnknown()}

	resp.Schema = schema.Schema{
		Description: "Which certificate serves one DSM service (Control Panel > Security > Certificate > Settings), such as a " +
			"reverse proxy rule (`ReverseProxy` and the rule's id) or FTPS (`smbftpd` and `ftpd`); every service is served by exactly " +
			"one certificate. The provider refuses services DSM marks as not settable. Binding DSM's own web service (`system` and " +
			"`default`) changes the certificate DSM serves on the HTTPS port the provider connects to, and DSM restarts its web server: " +
			"the provider waits for it, and its `tls_spki_sha256` pins or `ca_file` must accept the new certificate. Destroying the " +
			"binding moves the service back to the certificate it had before the first write (or the default certificate after an " +
			"import, or when that was the bound certificate itself), unless `restore_on_destroy` is false. Import with " +
			"`<subscriber>/<service>`.",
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

func (r *certificateServiceBindingResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"subscriber": identityschema.StringAttribute{Description: "The service's subscriber.", RequiredForImport: true},
			"service":    identityschema.StringAttribute{Description: "The service.", RequiredForImport: true},
		},
	}
}

func (r *certificateServiceBindingResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *certificateServiceBindingResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil || req.Plan.Raw.IsNull() {
		return
	}

	var plan bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || (!req.State.Raw.IsNull() && req.Plan.Raw.Equal(req.State.Raw)) {
		return
	}

	if kit.Known(plan.Subscriber) && kit.Known(plan.Service) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), plan.Subscriber.ValueString()+"/"+plan.Service.ValueString())...)
	}

	certs, err := dsmcertificate.List(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	// A service still unknown, or not listed yet, may come with this apply,
	// such as a rule or a package: it is looked up again before the write.
	if kit.Known(plan.Subscriber) && kit.Known(plan.Service) {
		if s, _, found := dsmcertificate.FindService(certs, plan.Subscriber.ValueString(), plan.Service.ValueString()); found {
			if why := unsettableReason(s); why != "" {
				resp.Diagnostics.AddAttributeError(path.Root("service"), "Service cannot be bound", why)
			}
		}
	}

	if kit.Known(plan.CertificateID) {
		requireCertificate(certs, plan.CertificateID.ValueString(), &resp.Diagnostics)
	}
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

	if _, found := dsmcertificate.ByID(certs, to); found {
		return to, true
	}

	def, ok := dsmcertificate.Default(certs)

	return def.ID, ok
}

// unsettableReason returns why the provider will not move s, or "".
func unsettableReason(s dsmcertificate.Service) string {
	if s.UserSettable != nil && !*s.UserSettable {
		return fmt.Sprintf("DSM does not let the certificate of %s (%s) be chosen.", s.DisplayName, s.Key())
	}

	return ""
}

func missingServiceDetail(certs []dsmcertificate.Certificate, plan bindingModel) string {
	var keys []string

	for _, c := range certs {
		for _, s := range c.Services {
			if unsettableReason(s) == "" {
				keys = append(keys, s.Key())
			}
		}
	}

	return fmt.Sprintf("DSM lists no service %s/%s. Services it offers: %s.", plan.Subscriber.ValueString(), plan.Service.ValueString(), strings.Join(keys, ", "))
}

// requireCertificate reports an error when certs, what DSM lists, has no
// certificate id.
func requireCertificate(certs []dsmcertificate.Certificate, id string, diags *diag.Diagnostics) bool {
	if _, found := dsmcertificate.ByID(certs, id); !found {
		diags.AddAttributeError(path.Root("certificate_id"), "No such certificate", fmt.Sprintf("DSM lists no certificate %s.", id))
		return false
	}

	return true
}

// move binds s, now on certificate from, to certificate to, and reads until
// DSM shows it.
func (r *certificateServiceBindingResource) move(ctx context.Context, s dsmcertificate.Service, from, to string, diags *diag.Diagnostics) bool {
	c := r.data.Client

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
		Budget:  r.data.Budget(readBackBudget),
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

// locatedService is a binding's service as DSM lists it.
type locatedService struct {
	service dsmcertificate.Service
	// under is the certificate the service is on.
	under dsmcertificate.Certificate
	// certs is every certificate DSM lists.
	certs []dsmcertificate.Certificate
}

// locateService finds the service of the binding m, or found=false.
func (r *certificateServiceBindingResource) locateService(ctx context.Context, m bindingModel) (locatedService, bool, error) {
	certs, err := dsmcertificate.List(ctx, r.data.Client)
	if err != nil {
		return locatedService{}, false, err
	}

	s, under, found := dsmcertificate.FindService(certs, m.Subscriber.ValueString(), m.Service.ValueString())

	return locatedService{service: s, under: under, certs: certs}, found, nil
}

// bind puts the service of the binding m on certificate to, if it is not there
// already. It returns the service as it was before, and false with the error
// in diags when the service is not on that certificate now.
func (r *certificateServiceBindingResource) bind(ctx context.Context, m bindingModel, to string, diags *diag.Diagnostics) (locatedService, bool) {
	l, found, err := r.locateService(ctx, m)
	if err != nil {
		kit.AddError(diags, "Reading DSM certificates", err)
		return l, false
	}

	if !found {
		diags.AddAttributeError(path.Root("service"), "No such service", missingServiceDetail(l.certs, m))
		return l, false
	}

	if !requireCertificate(l.certs, to, diags) {
		return l, false
	}

	return l, l.under.ID == to || r.move(ctx, l.service, l.under.ID, to, diags)
}

func (r *certificateServiceBindingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	before, ok := r.bind(ctx, plan, plan.CertificateID.ValueString(), &resp.Diagnostics)
	if !ok {
		return
	}

	plan.OriginalCertificateID = types.StringValue(before.under.ID)
	r.save(ctx, &resp.State, resp.Identity, plan, before.service, &resp.Diagnostics)
}

func (r *certificateServiceBindingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state bindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	l, found, err := r.locateService(ctx, state)
	if err == nil && !found {
		// The list carries no total; read once more before forgetting.
		l, found, err = r.locateService(ctx, state)
	}

	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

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

	state.CertificateID = types.StringValue(l.under.ID)
	r.save(ctx, &resp.State, resp.Identity, state, l.service, &resp.Diagnostics)
}

func (r *certificateServiceBindingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state bindingModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	before, ok := r.bind(ctx, state, plan.CertificateID.ValueString(), &resp.Diagnostics)
	if !ok {
		return
	}

	plan.OriginalCertificateID = state.OriginalCertificateID
	r.save(ctx, &resp.State, resp.Identity, plan, before.service, &resp.Diagnostics)
}

func (r *certificateServiceBindingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state bindingModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() || !state.RestoreOnDestroy.ValueBool() {
		return
	}

	l, found, err := r.locateService(ctx, state)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates before restoring the binding", err)
		return
	}

	if !found {
		return
	}

	to, ok := restoreTarget(l.certs, state)
	if !ok {
		resp.Diagnostics.AddError("No certificate to restore the binding to",
			fmt.Sprintf("The original certificate of %s is gone and DSM lists no default certificate.", l.service.Key()))
		return
	}

	if l.under.ID != to {
		r.move(ctx, l.service, l.under.ID, to, &resp.Diagnostics)
	}
}

func (r *certificateServiceBindingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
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

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("subscriber"), subscriber)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("service"), service)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("restore_on_destroy"), true)...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, bindingIdentityModel{Subscriber: types.StringValue(subscriber), Service: types.StringValue(service)})...)
	}
}

func (r *certificateServiceBindingResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m bindingModel, s dsmcertificate.Service, diags *diag.Diagnostics) {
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
