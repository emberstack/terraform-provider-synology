package certificate

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*certificatesDataSource)(nil)

// certificateAttributes are what both data sources show of a certificate.
func certificateAttributes() map[string]schema.Attribute {
	str := func(d string) schema.StringAttribute { return schema.StringAttribute{Description: d, Computed: true} }
	flag := func(d string) schema.BoolAttribute { return schema.BoolAttribute{Description: d, Computed: true} }

	return map[string]schema.Attribute{
		"id":                  str("DSM's id for the certificate."),
		"description":         str("The certificate's description; DSM's own certificates may have none."),
		"common_name":         str("The subject's common name."),
		"issuer_common_name":  str("The issuer's common name."),
		"signature_algorithm": str("The signature algorithm."),
		"not_before":          str("Start of validity (RFC 3339)."),
		"not_after":           str("End of validity (RFC 3339)."),
		"subject_alternative_names": schema.ListAttribute{
			Description: "The subject alternative names.", ElementType: types.StringType, Computed: true,
		},
		"is_default":     flag("Whether this is DSM's default certificate."),
		"is_broken":      flag("Whether DSM reports the certificate broken."),
		"renewable":      flag("Whether DSM can renew it, as for Let's Encrypt certificates."),
		"user_deletable": flag("Whether DSM lets it be deleted."),
		"services": schema.ListNestedAttribute{
			Description:  "The services the certificate serves.",
			Computed:     true,
			NestedObject: schema.NestedAttributeObject{Attributes: serviceAttributes()},
		},
	}
}

// serviceAttributes are what both data sources show of a service. The
// resource's schema lists the same ones.
func serviceAttributes() map[string]schema.Attribute {
	str := func(d string) schema.StringAttribute { return schema.StringAttribute{Description: d, Computed: true} }

	return map[string]schema.Attribute{
		"subscriber":   str("The service's subscriber, such as `ReverseProxy`."),
		"service":      str("The service, such as a reverse proxy rule's id."),
		"display_name": str("The service's name, as DSM shows it."),
	}
}

var (
	certificateTypes = attributeTypes(certificateAttributes())
	serviceTypes     = attributeTypes(serviceAttributes())
)

func attributeTypes(attrs map[string]schema.Attribute) map[string]attr.Type {
	out := make(map[string]attr.Type, len(attrs))
	for name, a := range attrs {
		out[name] = a.GetType()
	}

	return out
}

func certificateValues(c dsmcertificate.Certificate, diags *diag.Diagnostics) map[string]attr.Value {
	return map[string]attr.Value{
		"id":                        types.StringValue(c.ID),
		"description":               types.StringValue(c.Description),
		"common_name":               types.StringValue(c.Subject.CommonName),
		"issuer_common_name":        types.StringValue(c.Issuer.CommonName),
		"signature_algorithm":       types.StringValue(c.SignatureAlgorithm),
		"not_before":                timeText(c.NotBefore),
		"not_after":                 timeText(c.NotAfter),
		"subject_alternative_names": stringList(c.SubjectAltNames, diags),
		"is_default":                types.BoolValue(c.IsDefault),
		"is_broken":                 types.BoolValue(c.IsBroken),
		"renewable":                 types.BoolValue(c.Renewable),
		"user_deletable":            types.BoolValue(c.UserDeletable),
		"services":                  servicesList(c.Services, diags),
	}
}

// NewCertificatesDataSource returns the synology_certificates data source.
func NewCertificatesDataSource() datasource.DataSource {
	return &certificatesDataSource{}
}

type certificatesDataSource struct {
	data *kit.ProviderData
}

func (d *certificatesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_certificates"
}

func (d *certificatesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists every certificate DSM holds (Control Panel > Security > Certificate) with the services each serves; " +
			"every service is listed under exactly one certificate. DSM lists no PEM, key or fingerprint.",
		Attributes: map[string]schema.Attribute{
			"certificates": schema.ListNestedAttribute{
				Description:  "Certificates, sorted by description, then id.",
				Computed:     true,
				NestedObject: schema.NestedAttributeObject{Attributes: certificateAttributes()},
			},
		},
	}
}

func (d *certificatesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *certificatesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	certs, err := dsmcertificate.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	items := make([]attr.Value, 0, len(certs))

	for _, c := range certs {
		v, diags := types.ObjectValue(certificateTypes, certificateValues(c, &resp.Diagnostics))
		resp.Diagnostics.Append(diags...)
		items = append(items, v)
	}

	list, diags := types.ListValue(types.ObjectType{AttrTypes: certificateTypes}, items)
	resp.Diagnostics.Append(diags...)

	if !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("certificates"), list)...)
	}
}
