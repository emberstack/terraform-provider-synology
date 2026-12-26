package certificate

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcertificate "github.com/emberstack/terraform-provider-synology/internal/dsm/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ datasource.DataSourceWithConfigure      = (*certificateDataSource)(nil)
	_ datasource.DataSourceWithValidateConfig = (*certificateDataSource)(nil)
)

// NewCertificateDataSource returns the synology_certificate data source.
func NewCertificateDataSource() datasource.DataSource {
	return &certificateDataSource{}
}

type certificateDataSource struct {
	data *kit.ProviderData
}

func (d *certificateDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_certificate"
}

func (d *certificateDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	attrs := certificateAttributes()
	attrs["id"] = schema.StringAttribute{Description: "DSM's id for the certificate. Set exactly one of `id`, `description` and `domain`.", Optional: true, Computed: true}
	attrs["description"] = schema.StringAttribute{Description: "The certificate's description. Set exactly one of `id`, `description` and `domain`.", Optional: true, Computed: true}
	attrs["domain"] = schema.StringAttribute{
		Description: "A host name the certificate must cover: its common name or a subject alternative name, where `*.example.com` " +
			"covers one label below example.com. Set exactly one of `id`, `description` and `domain`.",
		Optional: true,
	}

	resp.Schema = schema.Schema{
		Description: "Reads one certificate DSM holds, found by id, description or a domain it covers. Finding none, or several, is an error.",
		Attributes:  attrs,
	}
}

func (d *certificateDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

// certificateLookup is the configuration: exactly one attribute is set.
type certificateLookup struct {
	ID          types.String
	Description types.String
	Domain      types.String
}

func lookupFrom(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) certificateLookup {
	var l certificateLookup

	diags.Append(config.GetAttribute(ctx, path.Root("id"), &l.ID)...)
	diags.Append(config.GetAttribute(ctx, path.Root("description"), &l.Description)...)
	diags.Append(config.GetAttribute(ctx, path.Root("domain"), &l.Domain)...)

	return l
}

// matcher returns what l looks for, as text, and whether a certificate is it.
func (l certificateLookup) matcher() (string, func(dsmcertificate.Certificate) bool) {
	switch {
	case !l.ID.IsNull():
		id := l.ID.ValueString()
		return "id " + id, func(c dsmcertificate.Certificate) bool { return c.ID == id }
	case !l.Description.IsNull():
		desc := l.Description.ValueString()
		return fmt.Sprintf("description %q", desc), func(c dsmcertificate.Certificate) bool { return c.Description == desc }
	default:
		domain := l.Domain.ValueString()
		return "domain " + domain, func(c dsmcertificate.Certificate) bool { return coversHost(c, domain) }
	}
}

func (d *certificateDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	lookup := lookupFrom(ctx, req.Config, &resp.Diagnostics)

	set := 0
	for _, v := range []types.String{lookup.ID, lookup.Description, lookup.Domain} {
		if !v.IsNull() {
			set++
		}
	}

	if set != 1 {
		resp.Diagnostics.AddError("Set one lookup", "Set exactly one of id, description and domain.")
	}
}

// covers reports whether name matches host: equal without case, or a
// wildcard covering one label.
func covers(name, host string) bool {
	name, host = strings.ToLower(name), strings.ToLower(host)
	if name == host {
		return true
	}

	suffix, ok := strings.CutPrefix(name, "*.")
	if !ok {
		return false
	}

	label, rest, found := strings.Cut(host, ".")

	return found && label != "" && rest == suffix
}

func coversHost(c dsmcertificate.Certificate, host string) bool {
	if covers(c.Subject.CommonName, host) {
		return true
	}

	for _, n := range c.SubjectAltNames {
		if covers(n, host) {
			return true
		}
	}

	return false
}

func (d *certificateDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	lookup := lookupFrom(ctx, req.Config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	certs, err := dsmcertificate.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	what, matches := lookup.matcher()

	var match []dsmcertificate.Certificate

	for _, c := range certs {
		if matches(c) {
			match = append(match, c)
		}
	}

	if len(match) != 1 {
		found := fmt.Sprintf("%d certificates match %s", len(match), what)

		if len(match) > 0 {
			ids := make([]string, 0, len(match))
			for _, c := range match {
				ids = append(ids, c.ID)
			}

			found += " (" + strings.Join(ids, ", ") + ")"
		}

		resp.Diagnostics.AddError("No single certificate found", found+"; the lookup needs exactly one.")

		return
	}

	values := certificateValues(match[0], &resp.Diagnostics)
	for name, v := range values {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), v)...)
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), lookup.Domain)...)
}
