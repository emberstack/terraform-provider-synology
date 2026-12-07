package certificate

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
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

type certificateLookup struct {
	ID          types.String `tfsdk:"id"`
	Description types.String `tfsdk:"description"`
	Domain      types.String `tfsdk:"domain"`
}

func (d *certificateDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var lookup certificateLookup
	for _, name := range []string{"id", "description", "domain"} {
		var v types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(name), &v)...)

		switch name {
		case "id":
			lookup.ID = v
		case "description":
			lookup.Description = v
		default:
			lookup.Domain = v
		}
	}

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
	var lookup certificateLookup
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("id"), &lookup.ID)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("description"), &lookup.Description)...)
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("domain"), &lookup.Domain)...)

	if resp.Diagnostics.HasError() {
		return
	}

	certs, err := dsmcertificate.List(ctx, d.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM certificates", err)
		return
	}

	var (
		match []dsmcertificate.Certificate
		what  string
	)

	for _, c := range certs {
		switch {
		case !lookup.ID.IsNull():
			what = "id " + lookup.ID.ValueString()
			if c.ID == lookup.ID.ValueString() {
				match = append(match, c)
			}
		case !lookup.Description.IsNull():
			what = fmt.Sprintf("description %q", lookup.Description.ValueString())
			if c.Description == lookup.Description.ValueString() {
				match = append(match, c)
			}
		default:
			what = "domain " + lookup.Domain.ValueString()
			if coversHost(c, lookup.Domain.ValueString()) {
				match = append(match, c)
			}
		}
	}

	if len(match) != 1 {
		ids := make([]string, 0, len(match))
		for _, c := range match {
			ids = append(ids, c.ID)
		}

		resp.Diagnostics.AddError("No single certificate found",
			fmt.Sprintf("%d certificates match %s (%s); the lookup needs exactly one.", len(match), what, strings.Join(ids, ", ")))

		return
	}

	values := certificateValues(match[0], &resp.Diagnostics)
	for name, v := range values {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(name), v)...)
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("domain"), lookup.Domain)...)
}
