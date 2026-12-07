package certificate

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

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
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*certificateResource)(nil)
	_ resource.ResourceWithImportState    = (*certificateResource)(nil)
	_ resource.ResourceWithIdentity       = (*certificateResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*certificateResource)(nil)
	_ resource.ResourceWithValidateConfig = (*certificateResource)(nil)
)

// NewCertificateResource returns the synology_certificate resource.
func NewCertificateResource() resource.Resource {
	return &certificateResource{}
}

type certificateResource struct {
	data *kit.ProviderData
}

type certificateModel struct {
	ID                      types.String `tfsdk:"id"`
	Description             types.String `tfsdk:"description"`
	CertificatePEM          types.String `tfsdk:"certificate_pem"`
	IntermediatePEM         types.String `tfsdk:"intermediate_pem"`
	PrivateKeyWO            types.String `tfsdk:"private_key_wo"`
	PrivateKeyWOVersion     types.Int64  `tfsdk:"private_key_wo_version"`
	DeletionProtection      types.Bool   `tfsdk:"deletion_protection"`
	CommonName              types.String `tfsdk:"common_name"`
	SubjectAlternativeNames types.List   `tfsdk:"subject_alternative_names"`
	IssuerCommonName        types.String `tfsdk:"issuer_common_name"`
	SignatureAlgorithm      types.String `tfsdk:"signature_algorithm"`
	NotBefore               types.String `tfsdk:"not_before"`
	NotAfter                types.String `tfsdk:"not_after"`
	IsDefault               types.Bool   `tfsdk:"is_default"`
	Services                types.List   `tfsdk:"services"`
}

type certificateIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

func (r *certificateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_certificate"
}

func (r *certificateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	computed := func(description string) schema.StringAttribute {
		return schema.StringAttribute{Description: description, Computed: true}
	}

	resp.Schema = schema.Schema{
		Description: "A certificate imported into DSM (Control Panel > Security > Certificate), with its private key and any " +
			"intermediate certificates. The key is write-only: it is sent to DSM with every import and never stored in state or plans. " +
			"The provider never makes a certificate the default, and refuses, at plan time, to replace, rename or delete the default certificate " +
			"or the one serving DSM's own web interface and Web API, since that would change the certificate DSM serves on the HTTPS " +
			"port the provider connects to. DSM does not keep descriptions unique; the provider refuses a description another " +
			"certificate has. DSM lists no PEM or fingerprint, so a certificate is compared by its subject, subject alternative names, " +
			"issuer and validity: when those read differently from `certificate_pem`, the next plan imports it again. Bind services to " +
			"it with `synology_certificate_service_binding`; deleting a certificate that still serves a service is refused.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id for the certificate, six characters. Replacing the material keeps it.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Description: "The certificate's description, 1-64 characters, unique among DSM's certificates.",
				Required:    true,
			},
			"certificate_pem": schema.StringAttribute{
				Description: "The certificate, exactly one PEM block. Changing it imports the new material into the same certificate " +
					"(the id and the services it serves stay), and needs a new `private_key_wo_version`.",
				Required: true,
			},
			"intermediate_pem": schema.StringAttribute{
				Description: "Intermediate certificates, one or more PEM blocks, sent with the certificate. Changing it needs a new " +
					"`private_key_wo_version`. " +
					"After `terraform import` the chain is not compared, so a configured one reaches DSM only with the next new " +
					"`private_key_wo_version`.",
				Optional: true,
			},
			"private_key_wo": schema.StringAttribute{
				Description: "The certificate's private key in PEM, RSA of more than 1024 bits or ECDSA, without a passphrase. " +
					"Write-only: sent with an import, never stored. Required to create, and whenever the material changes. " +
					"The key still passes through Terraform's configuration: keep it in an ephemeral variable or a secret store.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"private_key_wo_version": schema.Int64Attribute{
				Description: "Version of `private_key_wo`. Change it to import the material again, with the key; a change of " +
					"`certificate_pem` or `intermediate_pem` needs one. " +
					"After `terraform import`, the first apply imports nothing when DSM's certificate reads the same as " +
					"`certificate_pem`, whatever the version: it records the version, `certificate_pem` and `intermediate_pem`, and " +
					"renames the certificate when `description` differs.",
				Optional: true,
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, the provider refuses to delete the certificate. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"common_name":         computed("The subject's common name, as DSM lists it."),
			"issuer_common_name":  computed("The issuer's common name."),
			"signature_algorithm": computed("The signature algorithm, such as `sha256WithRSAEncryption`."),
			"not_before":          computed("Start of validity (RFC 3339)."),
			"not_after":           computed("End of validity (RFC 3339)."),
			"subject_alternative_names": schema.ListAttribute{
				Description: "The subject alternative names, as DSM lists them.",
				ElementType: types.StringType,
				Computed:    true,
			},
			"is_default": schema.BoolAttribute{
				Description: "Whether this is DSM's default certificate, the one services use unless bound to another.",
				Computed:    true,
			},
			"services": schema.ListNestedAttribute{
				Description: "The services this certificate serves.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"subscriber":   schema.StringAttribute{Description: "The service's subscriber, such as `ReverseProxy`.", Computed: true},
						"service":      schema.StringAttribute{Description: "The service, such as a reverse proxy rule's id.", Computed: true},
						"display_name": schema.StringAttribute{Description: "The service's name, as DSM shows it.", Computed: true},
					},
				},
			},
		},
	}
}

func (r *certificateResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's id for the certificate.", RequiredForImport: true},
		},
	}
}

func (r *certificateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *certificateResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config certificateModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Description; known(v) {
		if n := utf8.RuneCountInString(v.ValueString()); n < 1 || n > maxDescription || strings.TrimSpace(v.ValueString()) == "" {
			resp.Diagnostics.AddAttributeError(path.Root("description"), "Invalid description",
				fmt.Sprintf("DSM takes a certificate description of 1-%d characters.", maxDescription))
		}
	}

	var p parsed

	if v := config.CertificatePEM; known(v) {
		var why string
		if p, why = parseCertificate(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("certificate_pem"), "Invalid certificate", "certificate_pem "+why+".")
		}
	}

	if v := config.IntermediatePEM; known(v) {
		if why := checkIntermediates(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("intermediate_pem"), "Invalid intermediate certificates", "intermediate_pem "+why+".")
		}
	}

	if v := config.PrivateKeyWO; known(v) {
		if why := checkKey(v.ValueString(), p.cert); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("private_key_wo"), "Invalid private key", why+".")
		}
	}

	if !config.PrivateKeyWO.IsNull() && config.PrivateKeyWOVersion.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("private_key_wo_version"), "Missing private_key_wo_version",
			"private_key_wo is never stored, so the provider sends it only when private_key_wo_version changes. Set it, for example to 1.")
	}
}

// material reports whether plan imports material into the certificate in
// state: its certificate reads differently from what DSM shows, or, for a
// certificate the provider imported, its PEM or key version changed.
func material(plan, state certificateModel) bool {
	if !known(plan.CertificatePEM) {
		return true
	}

	p, why := parseCertificate(plan.CertificatePEM.ValueString())
	if why != "" || p.CommonName != state.CommonName.ValueString() || p.IssuerCommonName != state.IssuerCommonName.ValueString() ||
		timeText(p.NotBefore).ValueString() != state.NotBefore.ValueString() || timeText(p.NotAfter).ValueString() != state.NotAfter.ValueString() {
		return true
	}

	var sans []string
	_ = state.SubjectAlternativeNames.ElementsAs(context.Background(), &sans, false)

	if !sameNames(sans, p.SubjectAltNames) {
		return true
	}

	// After an import, or once DSM's material changed, state has no PEM:
	// a configuration whose identity matches DSM's is the same
	// certificate, whatever its key version.
	if state.CertificatePEM.IsNull() {
		return false
	}

	return !plan.PrivateKeyWOVersion.Equal(state.PrivateKeyWOVersion) ||
		plan.CertificatePEM.ValueString() != state.CertificatePEM.ValueString() || !plan.IntermediatePEM.Equal(state.IntermediatePEM)
}

func (r *certificateResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var state certificateModel
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if req.Plan.Raw.IsNull() {
		if state.DeletionProtection.ValueBool() {
			resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(certKind, state.Description.ValueString()))
			return
		}

		// Services bound to it are checked at apply time only: a binding
		// destroyed in the same run moves its service away first.
		r.refuseDSMChange(ctx, state.ID.ValueString(), "Deleting", false, &resp.Diagnostics)

		return
	}

	var plan certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var keySet types.String
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("private_key_wo"), &keySet)...)

	if req.State.Raw.IsNull() {
		if keySet.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("private_key_wo"), "Missing private key",
				"DSM imports a certificate with its private key: set private_key_wo and private_key_wo_version.")
		}

		r.plannedIdentity(ctx, &plan, &resp.Diagnostics)
		plan.IsDefault = types.BoolValue(false)
		plan.Services = servicesList(nil, &resp.Diagnostics)
		// The description is checked when the certificate is created: at
		// plan time a certificate this apply replaces still holds it.
		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)

		return
	}

	if req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	if !material(plan, state) {
		if !plan.Description.Equal(state.Description) {
			r.refuseDSMChange(ctx, state.ID.ValueString(), "Renaming", false, &resp.Diagnostics)
		}

		r.checkDescription(ctx, plan.Description, state.ID.ValueString(), &resp.Diagnostics)

		return
	}

	switch {
	case plan.PrivateKeyWOVersion.Equal(state.PrivateKeyWOVersion):
		resp.Diagnostics.AddAttributeError(path.Root("private_key_wo_version"), "New material needs the private key",
			"certificate_pem or intermediate_pem changes, or DSM holds a different certificate, and DSM imports a certificate only "+
				"with its key. Set private_key_wo to the key and change private_key_wo_version.")
	case keySet.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("private_key_wo"), "Missing private key",
			"private_key_wo_version changes, so the provider imports the certificate again, with its key: set private_key_wo.")
	}

	r.plannedIdentity(ctx, &plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	r.refuseDSMChange(ctx, state.ID.ValueString(), "Replacing", false, &resp.Diagnostics)
	r.checkDescription(ctx, plan.Description, state.ID.ValueString(), &resp.Diagnostics)
}

// plannedIdentity sets the computed identity attributes from the planned
// PEM, or unknown.
func (r *certificateResource) plannedIdentity(_ context.Context, plan *certificateModel, diags *diag.Diagnostics) {
	plan.CommonName, plan.IssuerCommonName = types.StringUnknown(), types.StringUnknown()
	plan.NotBefore, plan.NotAfter = types.StringUnknown(), types.StringUnknown()
	plan.SubjectAlternativeNames = types.ListUnknown(types.StringType)
	plan.SignatureAlgorithm = types.StringUnknown()

	if !known(plan.CertificatePEM) {
		return
	}

	if p, why := parseCertificate(plan.CertificatePEM.ValueString()); why == "" {
		plan.CommonName, plan.IssuerCommonName = types.StringValue(p.CommonName), types.StringValue(p.IssuerCommonName)
		plan.NotBefore, plan.NotAfter = timeText(p.NotBefore), timeText(p.NotAfter)
		plan.SubjectAlternativeNames = stringList(p.SubjectAltNames, diags)
	}
}

// refuseDSMChange reports, when DSM lists certificate id as the one it
// serves itself, that what would change it. With bound, it also reports the
// services the certificate still serves.
func (r *certificateResource) refuseDSMChange(ctx context.Context, id, what string, bound bool, diags *diag.Diagnostics) {
	if r.data == nil || id == "" {
		return
	}

	cert, found, err := dsmcertificate.Find(ctx, r.data.Client, id)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM certificates", err)
	case !found:
	case guardsDSM(cert):
		diags.AddError("Certificate serves DSM itself", servesDSMDetail(cert, what))
	case bound && len(cert.Services) > 0:
		names := make([]string, 0, len(cert.Services))
		for _, s := range cert.Services {
			names = append(names, fmt.Sprintf("%s (%s)", s.DisplayName, s.Key()))
		}

		diags.AddError("Certificate still serves services",
			fmt.Sprintf("Certificate %q serves %s. DSM would move them to its default certificate; bind them elsewhere first, with "+
				"synology_certificate_service_binding or in Control Panel > Security > Certificate > Settings.", cert.Description, strings.Join(names, ", ")))
	}
}

// descriptionLock serializes a description's uniqueness check with the write
// that takes it. It is not the key the certificate writes take themselves.
const descriptionLock = "synology_certificate description"

// checkDescription reports another certificate with the description.
func (r *certificateResource) checkDescription(ctx context.Context, desc types.String, self string, diags *diag.Diagnostics) {
	if r.data == nil || !known(desc) {
		return
	}

	certs, err := dsmcertificate.List(ctx, r.data.Client)
	if err != nil {
		kit.AddError(diags, "Reading DSM certificates", err)
		return
	}

	for _, c := range certs {
		if c.ID != self && c.Description == desc.ValueString() {
			diags.AddAttributeError(path.Root("description"), "Certificate description is taken",
				fmt.Sprintf("DSM already has a certificate described %q (id %s). Descriptions identify certificates, so the provider keeps "+
					"them unique: import that certificate with an import block, or choose another description.", c.Description, c.ID))
		}
	}
}

// materialFrom reads what an import sends: the PEMs from the plan and the
// key from the configuration, where write-only values live.
func materialFrom(ctx context.Context, plan certificateModel, config tfsdk.Config, diags *diag.Diagnostics) dsmcertificate.Material {
	var key types.String
	diags.Append(config.GetAttribute(ctx, path.Root("private_key_wo"), &key)...)

	m := dsmcertificate.Material{Key: []byte(key.ValueString()), Certificate: []byte(plan.CertificatePEM.ValueString())}
	if known(plan.IntermediatePEM) {
		m.Intermediate = []byte(plan.IntermediatePEM.ValueString())
	}

	return m
}

func (r *certificateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	desc := plan.Description.ValueString()
	want, _ := parseCertificate(plan.CertificatePEM.ValueString())
	m := materialFrom(ctx, plan, req.Config, &resp.Diagnostics)

	// Two certificates of one apply could both find a description free:
	// the check and the write that takes it run one at a time.
	defer dsm.Serialize(c, descriptionLock)()

	r.checkDescription(ctx, plan.Description, "", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	byDescription := func(ctx context.Context) (dsmcertificate.Certificate, bool, error) {
		certs, err := dsmcertificate.List(ctx, c)
		if err != nil {
			return dsmcertificate.Certificate{}, false, err
		}

		var match []dsmcertificate.Certificate

		for _, cert := range certs {
			if cert.Description == desc && sameIdentity(cert, want) {
				match = append(match, cert)
			}
		}

		if len(match) != 1 {
			return dsmcertificate.Certificate{}, false, nil
		}

		return match[0], true, nil
	}

	result, err := dsmcertificate.Import(ctx, c, "", desc, m)
	if err != nil {
		if client.OutcomeUnknown(err) {
			// Read instead of importing again.
			if cert, found, readErr := byDescription(ctx); readErr == nil && found {
				r.save(ctx, &resp.State, resp.Identity, plan, cert, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, certKind, desc, plan.DeletionProtection.ValueBool())
			}
		}

		kit.AddError(&resp.Diagnostics, "Importing DSM certificate", err)

		return
	}

	budget := r.data.Budget(readBackBudget)
	if err := waitRestart(ctx, r.data, result); err != nil {
		kit.CreatedUnread(&resp.Diagnostics, certKind, desc, err)
		return
	}

	var created dsmcertificate.Certificate

	found, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		if result.ID == "" {
			cert, found, err := byDescription(ctx)
			created = cert

			return found, err
		}

		cert, found, err := dsmcertificate.Find(ctx, c, result.ID)
		created = cert

		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, certKind, desc, err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("DSM accepted the import, but the certificate did not appear",
			fmt.Sprintf("No certificate described %q appeared. Check Control Panel > Security > Certificate.", desc))
		return
	}

	r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)

	if created.Description != desc || !sameIdentity(created, want) {
		kit.NotStored(&resp.Diagnostics, certKind, "description or certificate", plan.DeletionProtection.ValueBool())
	}
}

func (r *certificateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state certificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	cert, found, err := dsmcertificate.Find(ctx, c, id)
	if err == nil && !found {
		// The list carries no total; read once more before forgetting.
		cert, found, err = dsmcertificate.Find(ctx, c, id)
	}

	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificate", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	// An import has only the id.
	if state.DeletionProtection.IsNull() {
		state.DeletionProtection = types.BoolValue(true)
	}

	// Material replaced in DSM: the configured PEM no longer describes the
	// certificate, so the next plan imports it again.
	if known(state.CertificatePEM) {
		if p, why := parseCertificate(state.CertificatePEM.ValueString()); why != "" || !sameIdentity(cert, p) {
			state.CertificatePEM = types.StringNull()
		}
	}

	r.save(ctx, &resp.State, resp.Identity, state, cert, &resp.Diagnostics)
}

func (r *certificateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	id := state.ID.ValueString()
	desc := plan.Description.ValueString()
	budget := r.data.Budget(readBackBudget)

	current, found, err := dsmcertificate.Find(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificate before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Certificate is missing on DSM", fmt.Sprintf("DSM no longer lists certificate %s. Refresh to see what Terraform plans next.", id))
		return
	}

	defer dsm.Serialize(c, descriptionLock)()

	r.checkDescription(ctx, plan.Description, id, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	want, _ := parseCertificate(plan.CertificatePEM.ValueString())
	importing := material(plan, state)

	switch {
	case importing && guardsDSM(current):
		resp.Diagnostics.AddError("Certificate serves DSM itself", servesDSMDetail(current, "Replacing"))
		return
	case current.Description != desc && guardsDSM(current):
		resp.Diagnostics.AddError("Certificate serves DSM itself", servesDSMDetail(current, "Renaming"))
		return
	}

	var (
		result dsmcertificate.Result
		write  error
	)

	switch {
	case importing:
		result, write = dsmcertificate.Import(ctx, c, id, desc, materialFrom(ctx, plan, req.Config, &resp.Diagnostics))
	case current.Description != desc:
		result, write = dsmcertificate.SetDescription(ctx, c, id, desc)
	}

	switch {
	case write == nil:
		if err := waitRestart(ctx, r.data, result); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM's web server to restart", err)
			return
		}
	case importing && !client.OutcomeUnknown(write):
		// DSM refused the material. Reading it back cannot tell: a new
		// intermediate alone leaves the certificate's names as they were.
		kit.AddError(&resp.Diagnostics, "Importing DSM certificate", write)
		return
	case importing && current.Description == desc && sameIdentity(current, want):
		// The reply was lost, and DSM showed the configured certificate
		// already: a new chain or key alone reads back the same, so the
		// read cannot tell whether the import took. State keeps the prior
		// version, and the next apply imports again.
		kit.AddError(&resp.Diagnostics, "Importing DSM certificate", write)
		resp.Diagnostics.AddError("The import may not have taken",
			fmt.Sprintf("DSM's answer to the import into certificate %s was lost, and DSM lists the certificate the same before and after, "+
				"so the provider cannot tell whether DSM took the new material. The prior private_key_wo_version is kept, so the next apply imports it again.", id))

		return
	}

	last := current

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM certificate",
		Err:     write,
		Budget:  budget,
		Done: func(ctx context.Context) (bool, error) {
			cert, found, err := dsmcertificate.Find(ctx, c, id)
			if err != nil || !found {
				return false, err
			}

			last = cert

			return cert.Description == desc && sameIdentity(cert, want), nil
		},
		NotStored: fmt.Sprintf("Certificate %s reads back differently from the configuration.", id),
	})

	if !ok && !importing {
		r.save(ctx, &resp.State, resp.Identity, state, last, &resp.Diagnostics)
		return
	}

	if !ok {
		// The import may or may not have taken: keep the version, so the
		// next plan sends it again, and drop the PEM if DSM does not show it.
		state.Description = types.StringValue(last.Description)
		r.save(ctx, &resp.State, resp.Identity, state, last, &resp.Diagnostics)

		return
	}

	r.save(ctx, &resp.State, resp.Identity, plan, last, &resp.Diagnostics)
}

func (r *certificateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state certificateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if state.DeletionProtection.ValueBool() {
		resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(certKind, state.Description.ValueString()))
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	// Checked again: the plan may be old.
	r.refuseDSMChange(ctx, id, "Deleting", true, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	if _, found, err := dsmcertificate.Find(ctx, c, id); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificate before delete", err)
		return
	} else if !found {
		return
	}

	budget := r.data.Budget(readBackBudget)
	result, err := dsmcertificate.Delete(ctx, c, id)

	if err == nil {
		if err := waitRestart(ctx, r.data, result); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM's web server to restart", err)
			return
		}
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM certificate",
		Err:     err,
		Budget:  budget,
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmcertificate.Find(ctx, c, id)
			return !found, err
		},
		NotStored: fmt.Sprintf("Certificate %s is still listed.", id),
	})
}

func (r *certificateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("id"), req, resp)
}

// save writes DSM's certificate to state, with m's configuration.
func (r *certificateResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m certificateModel, cert dsmcertificate.Certificate, diags *diag.Diagnostics) {
	m.ID = types.StringValue(cert.ID)
	m.Description = types.StringValue(cert.Description)
	m.PrivateKeyWO = types.StringNull()
	m.CommonName = types.StringValue(cert.Subject.CommonName)
	m.IssuerCommonName = types.StringValue(cert.Issuer.CommonName)
	m.SignatureAlgorithm = types.StringValue(cert.SignatureAlgorithm)
	m.NotBefore, m.NotAfter = timeText(cert.NotBefore), timeText(cert.NotAfter)
	m.SubjectAlternativeNames = namesList(m.SubjectAlternativeNames, cert.SubjectAltNames, diags)
	m.IsDefault = types.BoolValue(cert.IsDefault)
	m.Services = servicesList(cert.Services, diags)

	if m.DeletionProtection.IsNull() || m.DeletionProtection.IsUnknown() {
		m.DeletionProtection = types.BoolValue(true)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, certificateIdentityModel{ID: types.StringValue(cert.ID)})...)
	}
}
