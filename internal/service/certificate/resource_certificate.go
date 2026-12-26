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
			"`is_default` makes it DSM's default certificate; make another one the default before destroying it. Importing into the " +
			"certificate that serves DSM's own web interface and Web API changes the certificate DSM serves on its HTTPS port, the one " +
			"the provider connects to, and DSM restarts its web server: the provider waits for it, and its `tls_spki_sha256` pins or `ca_file` must accept the new certificate. DSM lists no PEM or fingerprint, so a certificate is compared " +
			"by its subject, subject alternative names, issuer and validity: when those read differently from `certificate_pem`, the next " +
			"plan imports it again, over whatever DSM holds by then. Bind services to " +
			"it with `synology_certificate_service_binding`; deleting a certificate that still serves a service is refused.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id for the certificate, six characters. Replacing the material keeps it.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Description: "The certificate's description, not blank. DSM lets several certificates have the same one.",
				Required:    true,
			},
			"certificate_pem": schema.StringAttribute{
				Description: "The certificate, as PEM; a chain may follow it, as in a fullchain file. Changing it imports the new material into the same certificate " +
					"(the id and the services it serves stay), with `private_key_wo`. Other line endings alone import nothing.",
				Required: true,
			},
			"intermediate_pem": schema.StringAttribute{
				Description: "Intermediate certificates, one or more PEM blocks, sent with the certificate. Changing it imports the " +
					"material again, with `private_key_wo`. After `terraform import` the chain is not compared, so a configured one reaches " +
					"DSM only with the next import, such as for a new `private_key_wo_version`.",
				Optional: true,
			},
			"private_key_wo": schema.StringAttribute{
				Description: "The certificate's private key in PEM, RSA of more than 1024 bits, ECDSA or Ed25519, without a passphrase. " +
					"Write-only: sent with an import, never stored. Required to create, and whenever the material or " +
					"`private_key_wo_version` changes. " +
					"The key still passes through Terraform's configuration: keep it in an ephemeral variable or a secret store.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"private_key_wo_version": schema.Int64Attribute{
				Description: "Version of `private_key_wo`, required with it. Change it to import the same `certificate_pem` and " +
					"`intermediate_pem` again; a change of either is imported without a new version. " +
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
				Description: "Whether this is DSM's default certificate, the one a new service, such as a reverse proxy rule, starts on. " +
					"True makes it the default, and again when another certificate has become the default outside Terraform; the services " +
					"DSM already has stay on their certificates. Left unset, it is only read. DSM always has one default certificate, " +
					"so false on the one that is the default is refused unless another certificate becomes the default, which may happen " +
					"in the same apply. Set it to true on one certificate only.",
				Optional: true,
				Computed: true,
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

	if v := config.Description; kit.Known(v) {
		if strings.TrimSpace(v.ValueString()) == "" {
			resp.Diagnostics.AddAttributeError(path.Root("description"), "Invalid description", "Set a description that is not only spaces.")
		}
	}

	var leaf leafCertificate

	if v := config.CertificatePEM; kit.Known(v) {
		var why string
		if leaf, why = parseCertificate(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("certificate_pem"), "Invalid certificate", "certificate_pem "+why+".")
		}
	}

	if v := config.IntermediatePEM; kit.Known(v) {
		if why := checkIntermediates(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("intermediate_pem"), "Invalid intermediate certificates", "intermediate_pem "+why+".")
		}
	}

	if v := config.PrivateKeyWO; kit.Known(v) {
		if why := checkKey(v.ValueString(), leaf.cert); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("private_key_wo"), "Invalid private key", why+".")
		}
	}

	if !config.PrivateKeyWO.IsNull() && config.PrivateKeyWOVersion.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("private_key_wo_version"), "Missing private_key_wo_version",
			"private_key_wo is never stored, so the provider cannot see it change: a new private_key_wo_version imports the same "+
				"certificate_pem again. Set it, for example to 1.")
	}
}

// needsImport reports whether plan imports material into the certificate in
// state: its certificate reads differently from what DSM shows, or, for a
// certificate the provider imported, its PEMs or key version changed.
func needsImport(plan, state certificateModel) bool {
	if !kit.Known(plan.CertificatePEM) {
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
		!samePEM(plan.CertificatePEM, state.CertificatePEM) || !samePEM(plan.IntermediatePEM, state.IntermediatePEM)
}

func (r *certificateResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	var state certificateModel
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}

	if req.Plan.Raw.IsNull() {
		if state.DeletionProtection.ValueBool() {
			resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(certKind, state.Description.ValueString()))
		}

		// Services bound to it are checked at apply time only: a binding
		// destroyed in the same run moves its service away first.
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

		var isDefault types.Bool
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("is_default"), &isDefault)...)

		// DSM makes no imported certificate the default by itself.
		if isDefault.IsNull() {
			plan.IsDefault = types.BoolValue(false)
		}

		plannedIdentity(&plan, &resp.Diagnostics)

		if plan.IsDefault.Equal(types.BoolValue(false)) {
			plan.Services = servicesList(nil, &resp.Diagnostics)
		}

		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)

		return
	}

	if req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	if !needsImport(plan, state) {
		// DSM keeps the certificate, so what it says stays known.
		plan.CommonName, plan.IssuerCommonName = state.CommonName, state.IssuerCommonName
		plan.NotBefore, plan.NotAfter = state.NotBefore, state.NotAfter
		plan.SubjectAlternativeNames = state.SubjectAlternativeNames
		plan.SignatureAlgorithm = state.SignatureAlgorithm
		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)

		return
	}

	if keySet.IsNull() {
		resp.Diagnostics.AddAttributeError(path.Root("private_key_wo"), "Missing private key",
			"certificate_pem, intermediate_pem or private_key_wo_version changes, or DSM holds a different certificate, so the provider "+
				"imports the certificate again, and DSM takes one only with its key: set private_key_wo.")
	}

	plannedIdentity(&plan, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

// plannedIdentity sets the computed identity attributes from the planned
// PEM, or unknown.
func plannedIdentity(plan *certificateModel, diags *diag.Diagnostics) {
	plan.CommonName, plan.IssuerCommonName = types.StringUnknown(), types.StringUnknown()
	plan.NotBefore, plan.NotAfter = types.StringUnknown(), types.StringUnknown()
	plan.SubjectAlternativeNames = types.ListUnknown(types.StringType)
	plan.SignatureAlgorithm = types.StringUnknown()

	if !kit.Known(plan.CertificatePEM) {
		return
	}

	if p, why := parseCertificate(plan.CertificatePEM.ValueString()); why == "" {
		plan.CommonName, plan.IssuerCommonName = types.StringValue(p.CommonName), types.StringValue(p.IssuerCommonName)
		plan.NotBefore, plan.NotAfter = timeText(p.NotBefore), timeText(p.NotAfter)
		plan.SubjectAlternativeNames = stringList(p.SubjectAltNames, diags)
	}
}

// refuseBoundDelete reports the services certificate id still serves, which
// DSM would move to its default certificate if it were deleted.
func (r *certificateResource) refuseBoundDelete(ctx context.Context, id string, diags *diag.Diagnostics) {
	if r.data == nil || id == "" {
		return
	}

	cert, found, err := dsmcertificate.Find(ctx, r.data.Client, id)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM certificates", err)
	case !found:
	case len(cert.Services) > 0:
		names := make([]string, 0, len(cert.Services))
		for _, s := range cert.Services {
			names = append(names, fmt.Sprintf("%s (%s)", s.DisplayName, s.Key()))
		}

		diags.AddError("Certificate still serves services",
			fmt.Sprintf("Certificate %q serves %s. DSM would move them to its default certificate; bind them elsewhere first, with "+
				"synology_certificate_service_binding or in Control Panel > Security > Certificate > Settings.", cert.Description, strings.Join(names, ", ")))
	}
}

// materialFrom reads what an import sends: the PEMs from the plan and the
// key from the configuration, where write-only values live.
func materialFrom(ctx context.Context, plan certificateModel, config tfsdk.Config, diags *diag.Diagnostics) dsmcertificate.Material {
	var key types.String
	diags.Append(config.GetAttribute(ctx, path.Root("private_key_wo"), &key)...)

	m := dsmcertificate.Material{Key: []byte(key.ValueString()), Certificate: []byte(plan.CertificatePEM.ValueString())}
	if kit.Known(plan.IntermediatePEM) {
		m.Intermediate = []byte(plan.IntermediatePEM.ValueString())
	}

	return m
}

// createLock is the dsm.Serialize key held from the list before a new
// certificate's import to its outcome. The certificate writes take another key
// themselves.
const createLock = "synology_certificate create"

// defaultLock is the dsm.Serialize key held while a certificate becomes the
// default, and while an update reads whether its certificate is the default and
// writes it as that. Without it, the update of the certificate that was the
// default could take the default back from another one of the same apply.
const defaultLock = "synology_certificate default"

// importNew imports m as a new certificate described desc and returns DSM's
// answer, its id filled in. ok is false when no certificate is known to have
// been made; diags then say why. lost reports that DSM's answer was lost, also
// an error in diags, but the certificate it made was found.
//
// One new certificate is imported at a time. DSM allows several certificates
// of one description, so what tells the one a lost import made from the others
// is that its id was not listed before: no other import of this provider may
// come in between.
func (r *certificateResource) importNew(ctx context.Context, desc string, want leafCertificate, m dsmcertificate.Material,
	diags *diag.Diagnostics,
) (result dsmcertificate.Result, lost, ok bool) {
	c := r.data.Client

	defer dsm.Serialize(c, createLock)()

	before, err := dsmcertificate.List(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM certificates before the import", err)
		return result, false, false
	}

	result, err = dsmcertificate.Import(ctx, c, "", desc, false, m)
	if err == nil && result.ID != "" {
		return result, false, true
	}

	if err != nil {
		kit.AddError(diags, "Importing DSM certificate", err)

		if !client.OutcomeUnknown(err) {
			return result, false, false
		}
	}

	// DSM did not say which certificate it made, if any: read instead of
	// importing again.
	found, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		certs, err := dsmcertificate.List(ctx, c)
		if err != nil {
			return false, err
		}

		id, found := madeSince(before, certs, desc, want)
		result.ID = id

		return found, nil
	})
	if found {
		return result, err != nil, true
	}

	if readErr != nil {
		kit.AddError(diags, "Reading DSM certificates after the import", readErr)
	}

	diags.AddError("DSM certificate may have been created",
		fmt.Sprintf("DSM did not say which certificate the import of %q made, and the provider could not tell, so nothing is in state. "+
			"DSM allows several certificates of one description, so the next apply imports one more: first check Control Panel > Security > "+
			"Certificate for one this import made, and delete or import it.", desc))

	return result, false, false
}

// madeSince returns the id of the certificate an import of want, described
// desc, made: the only one that shows both and is not among before, the
// certificates listed ahead of the import.
func madeSince(before, after []dsmcertificate.Certificate, desc string, want leafCertificate) (string, bool) {
	var ids []string

	for _, cert := range after {
		if _, old := dsmcertificate.ByID(before, cert.ID); !old && cert.Description == desc && sameIdentity(cert, want) {
			ids = append(ids, cert.ID)
		}
	}

	if len(ids) != 1 {
		return "", false
	}

	return ids[0], true
}

func (r *certificateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan certificateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	desc := plan.Description.ValueString()
	want, _ := parseCertificate(plan.CertificatePEM.ValueString())

	m := materialFrom(ctx, plan, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	result, lost, ok := r.importNew(ctx, desc, want, m, &resp.Diagnostics)
	if !ok {
		return
	}

	// Saved even when it cannot be read back: DSM has it, and the next apply
	// would otherwise import it a second time.
	created, found := want.listed(result.ID, desc), false

	err := waitRestart(ctx, r.data, result)
	if err == nil {
		found, err = kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
			cert, found, err := dsmcertificate.Find(ctx, r.data.Client, result.ID)
			if found {
				created = cert
			}

			return found, err
		})
	}

	r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)

	switch {
	case !found:
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM certificate after the import", err)
		}

		resp.Diagnostics.AddError("DSM certificate created, but not read back",
			fmt.Sprintf("DSM imported the certificate %q as %s, but the provider could not read it back. It is saved as tainted, which plans "+
				"its replacement. Check it in Control Panel > Security > Certificate, and run terraform untaint to keep it.", desc, result.ID))
	case lost:
		kit.LostReply(&resp.Diagnostics, certKind, desc, plan.DeletionProtection.ValueBool())
	case created.Description != desc || !sameIdentity(created, want):
		kit.NotStored(&resp.Diagnostics, certKind, "description or certificate", plan.DeletionProtection.ValueBool())
	case plan.IsDefault.ValueBool():
		created, ok = r.makeDefault(ctx, created, &resp.Diagnostics)
		r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)

		if !ok {
			resp.Diagnostics.AddError("DSM certificate created, but not made the default",
				fmt.Sprintf("DSM imported the certificate %q as %s, but does not show it as its default certificate. It is saved as tainted, "+
					"which plans its replacement: run terraform untaint to keep it, and the next apply only makes it the default.", desc, result.ID))
		}
	}
}

// makeDefault makes cert, as DSM lists it, the default certificate, unless it
// is, and reads until DSM shows it. It returns the certificate as last read,
// and false with the error in diags when it is not known to be the default.
func (r *certificateResource) makeDefault(ctx context.Context, cert dsmcertificate.Certificate, diags *diag.Diagnostics) (dsmcertificate.Certificate, bool) {
	if cert.IsDefault {
		return cert, true
	}

	c := r.data.Client

	unlock := dsm.Serialize(c, defaultLock)
	result, err := dsmcertificate.MakeDefault(ctx, c, cert)

	unlock()

	if err == nil {
		if err := waitRestart(ctx, r.data, result); err != nil {
			kit.AddError(diags, "Waiting for DSM's web server to restart", err)
			return cert, false
		}
	}

	ok := kit.Settle(ctx, diags, kit.Write{
		Summary: "Making the DSM certificate the default",
		Err:     err,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			current, found, err := dsmcertificate.Find(ctx, c, cert.ID)
			if err != nil || !found {
				return false, err
			}

			cert = current

			return cert.IsDefault, nil
		},
		NotStored: fmt.Sprintf("Certificate %s is not listed as DSM's default certificate.", cert.ID),
	})

	return cert, ok
}

// handedOver waits until certificate id is not DSM's default, and reports an
// error when it still is. DSM has no write for that: another certificate has to
// become the default, which one of the same apply may be about to do.
func (r *certificateResource) handedOver(ctx context.Context, id string, diags *diag.Diagnostics) bool {
	ok, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		cert, _, err := dsmcertificate.Find(ctx, r.data.Client, id)
		return err == nil && !cert.IsDefault, err
	})

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM certificates before update", err)
	case !ok:
		diags.AddAttributeError(path.Root("is_default"), "Certificate is DSM's default",
			fmt.Sprintf("Certificate %s is DSM's default certificate, and DSM always has one, so it cannot just stop being it: make another "+
				"certificate the default instead, with is_default = true on a synology_certificate or in Control Panel > Security > "+
				"Certificate, or remove is_default here to leave it to DSM. Nothing was changed. If this apply made another certificate "+
				"the default only after this check, apply again.", id))
	}

	return ok && err == nil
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

	// Material replaced in DSM: the PEM in state no longer describes the
	// certificate, so the next plan imports the configured one again.
	if kit.Known(state.CertificatePEM) {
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
	want, _ := parseCertificate(plan.CertificatePEM.ValueString())

	if plan.IsDefault.Equal(types.BoolValue(false)) && !r.handedOver(ctx, id, &resp.Diagnostics) {
		return
	}

	current, result, settle, write := r.rewrite(ctx, plan, state, req.Config, want, &resp.Diagnostics)
	if !settle {
		return
	}

	if write == nil {
		if err := waitRestart(ctx, r.data, result); err != nil {
			kit.AddError(&resp.Diagnostics, "Waiting for DSM's web server to restart", err)
			return
		}
	}

	last := current

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM certificate",
		Err:     write,
		Budget:  r.data.Budget(readBackBudget),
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

	saved := plan
	if !ok {
		// Keep the prior PEMs and key version, so the next plan sends again
		// what DSM does not show by then.
		saved = state
	}

	if ok && plan.IsDefault.ValueBool() {
		last, _ = r.makeDefault(ctx, last, &resp.Diagnostics)
	}

	r.save(ctx, &resp.State, resp.Identity, saved, last, &resp.Diagnostics)
}

// rewrite sends what plan changes of the certificate in state, is_default
// aside: new material, or else a new description. It returns the certificate
// as it was before and DSM's answer. settle is false when there is nothing to
// read back; diags then say why.
func (r *certificateResource) rewrite(ctx context.Context, plan, state certificateModel, config tfsdk.Config, want leafCertificate,
	diags *diag.Diagnostics,
) (current dsmcertificate.Certificate, result dsmcertificate.Result, settle bool, err error) {
	c := r.data.Client
	id := state.ID.ValueString()
	desc := plan.Description.ValueString()

	defer dsm.Serialize(c, defaultLock)()

	current, found, err := dsmcertificate.Find(ctx, c, id)
	if err != nil {
		kit.AddError(diags, "Reading DSM certificate before update", err)
		return current, result, false, err
	}

	if !found {
		diags.AddError("Certificate is missing on DSM", fmt.Sprintf("DSM no longer lists certificate %s. Refresh to see what Terraform plans next.", id))
		return current, result, false, nil
	}

	// current.IsDefault keeps the default certificate the default, as DSM's
	// own editor does when it writes one.
	switch {
	case needsImport(plan, state):
		m := materialFrom(ctx, plan, config, diags)
		if diags.HasError() {
			return current, result, false, nil
		}

		result, settle, err = r.reimport(ctx, current, desc, want, m, diags)

		return current, result, settle, err
	case current.Description != desc:
		result, err = dsmcertificate.SetDescription(ctx, c, id, desc, current.IsDefault)
	}

	return current, result, true, err
}

// reimport imports m into the certificate current, described desc from then
// on. settle is false when a read-back cannot tell what became of the import;
// diags then say why, and state keeps what it had.
func (r *certificateResource) reimport(ctx context.Context, current dsmcertificate.Certificate, desc string, want leafCertificate,
	m dsmcertificate.Material, diags *diag.Diagnostics,
) (result dsmcertificate.Result, settle bool, err error) {
	result, err = dsmcertificate.Import(ctx, r.data.Client, current.ID, desc, current.IsDefault, m)

	switch {
	case err == nil:
		return result, true, nil
	case !client.OutcomeUnknown(err):
		// DSM refused the material. A new intermediate alone leaves the
		// certificate's names as they were, so a read would show the
		// configured certificate and hide the refusal.
		kit.AddError(diags, "Importing DSM certificate", err)

		return result, false, err
	case current.Description == desc && sameIdentity(current, want):
		// DSM showed the configured certificate already: a new chain or key
		// alone reads back the same.
		kit.AddError(diags, "Importing DSM certificate", err)
		diags.AddError("The import may not have taken",
			fmt.Sprintf("DSM's answer to the import into certificate %s was lost, and DSM lists the certificate the same before and after, "+
				"so the provider cannot tell whether DSM took the new material. State keeps the prior material and private_key_wo_version, so "+
				"the next apply imports it again.", current.ID))

		return result, false, err
	}

	return result, true, err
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

	r.refuseBoundDelete(ctx, id, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	cert, found, err := dsmcertificate.Find(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificate before delete", err)
		return
	}

	if !found {
		return
	}

	notDeleted := fmt.Sprintf("Certificate %s is still listed.", id)
	if cert.IsDefault {
		notDeleted += " It is DSM's default certificate: make another certificate the default first."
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
		NotStored: notDeleted,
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

	if !kit.Known(m.DeletionProtection) {
		m.DeletionProtection = types.BoolValue(true)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, certificateIdentityModel{ID: types.StringValue(cert.ID)})...)
	}
}
