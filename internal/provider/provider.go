// Package provider is the Terraform provider: its schema, its configuration
// from the provider block and the environment, and the list of resources, data
// sources and actions each service package contributes.
package provider

import (
	"context"
	"maps"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/accountpolicy"
	"github.com/emberstack/terraform-provider-synology/internal/service/acl"
	"github.com/emberstack/terraform-provider-synology/internal/service/apiinfo"
	"github.com/emberstack/terraform-provider-synology/internal/service/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/service/apppriv"
	"github.com/emberstack/terraform-provider-synology/internal/service/certificate"
	"github.com/emberstack/terraform-provider-synology/internal/service/configbackup"
	"github.com/emberstack/terraform-provider-synology/internal/service/container"
	"github.com/emberstack/terraform-provider-synology/internal/service/ddns"
	"github.com/emberstack/terraform-provider-synology/internal/service/delegation"
	"github.com/emberstack/terraform-provider-synology/internal/service/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/service/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/service/group"
	"github.com/emberstack/terraform-provider-synology/internal/service/indexing"
	"github.com/emberstack/terraform-provider-synology/internal/service/iscsi"
	"github.com/emberstack/terraform-provider-synology/internal/service/network"
	"github.com/emberstack/terraform-provider-synology/internal/service/nfsprivilege"
	"github.com/emberstack/terraform-provider-synology/internal/service/notification"
	"github.com/emberstack/terraform-provider-synology/internal/service/pkgcenter"
	"github.com/emberstack/terraform-provider-synology/internal/service/power"
	"github.com/emberstack/terraform-provider-synology/internal/service/quota"
	"github.com/emberstack/terraform-provider-synology/internal/service/region"
	"github.com/emberstack/terraform-provider-synology/internal/service/resourcemonitor"
	"github.com/emberstack/terraform-provider-synology/internal/service/security"
	"github.com/emberstack/terraform-provider-synology/internal/service/share"
	"github.com/emberstack/terraform-provider-synology/internal/service/snmp"
	"github.com/emberstack/terraform-provider-synology/internal/service/speedlimit"
	"github.com/emberstack/terraform-provider-synology/internal/service/storage"
	"github.com/emberstack/terraform-provider-synology/internal/service/support"
	"github.com/emberstack/terraform-provider-synology/internal/service/systeminfo"
	"github.com/emberstack/terraform-provider-synology/internal/service/task"
	"github.com/emberstack/terraform-provider-synology/internal/service/terminal"
	"github.com/emberstack/terraform-provider-synology/internal/service/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/service/upgrade"
	"github.com/emberstack/terraform-provider-synology/internal/service/user"
	"github.com/emberstack/terraform-provider-synology/internal/service/webdsm"
)

// TypeName is the provider's type: every resource and data source is named
// synology_<name>.
const TypeName = "synology"

var (
	_ provider.Provider                   = (*synologyProvider)(nil)
	_ provider.ProviderWithValidateConfig = (*synologyProvider)(nil)
	_ provider.ProviderWithActions        = (*synologyProvider)(nil)
)

type synologyProvider struct {
	version        string
	env            Env
	readBackBudget time.Duration
	// families are the API families the provider serves: families, plus
	// any a test adds.
	families []kit.Family
	// identify makes the NAS lookup for the NAS binding.
	identify func(*client.Client) kit.NASIdentity
}

type synologyProviderModel struct {
	Endpoint           types.String `tfsdk:"endpoint"`
	Username           types.String `tfsdk:"username"`
	CAFile             types.String `tfsdk:"ca_file"`
	InsecureSkipVerify types.Bool   `tfsdk:"insecure_skip_verify"`
	Timeout            types.String `tfsdk:"timeout"`
	TLSSPKISHA256      types.Set    `tfsdk:"tls_spki_sha256"`
	AllowNASRebind     types.Bool   `tfsdk:"allow_nas_rebind"`
}

// Option changes how New builds the provider.
type Option func(*synologyProvider)

// WithEnv makes the provider read its environment variables from env instead
// of the process environment. Tests use it to run in parallel.
func WithEnv(env Env) Option {
	return func(p *synologyProvider) { p.env = env }
}

// WithReadBackBudget replaces every resource's read-back budget. Tests use a
// short one, so a write the fake DSM acknowledges but never shows fails fast.
func WithReadBackBudget(d time.Duration) Option {
	return func(p *synologyProvider) { p.readBackBudget = d }
}

// New returns a constructor for the provider at the given version.
func New(version string, opts ...Option) func() provider.Provider {
	return func() provider.Provider {
		p := &synologyProvider{version: version, env: os.LookupEnv, families: families, identify: identify}
		for _, opt := range opts {
			opt(p)
		}

		return p
	}
}

func (p *synologyProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = TypeName
	resp.Version = p.version
}

func (p *synologyProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages Synology DSM through its Web API. The account must not use 2-factor authentication. " +
			"Its password is read from `" + EnvPassword + "` or from the file named in `" + EnvPasswordFile + "`, never from configuration.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				Description: "DSM origin, such as `https://nas.example.com:5001`. An `http://` origin works too, but nothing encrypts the connection: " +
					"the password travels in clear text, and `ca_file`, `insecure_skip_verify` and `tls_spki_sha256` are not used for the connection to DSM. Falls back to `" + EnvEndpoint + "`.",
				Optional: true,
			},
			"username": schema.StringAttribute{
				Description: "DSM account, without 2-factor authentication. Falls back to `" + EnvUsername + "`.",
				Optional:    true,
			},
			"ca_file": schema.StringAttribute{
				Description: "PEM bundle used as the only trust anchor for DSM's certificate. Conflicts with `insecure_skip_verify`. Falls back to `" + EnvCAFile + "`.",
				Optional:    true,
			},
			"insecure_skip_verify": schema.BoolAttribute{
				Description: "Skip TLS certificate and hostname verification, so any server can pass for DSM. Defaults to `false`. Falls back to `" + EnvInsecureSkipVerify + "`.",
				Optional:    true,
			},
			"timeout": schema.StringAttribute{
				Description: "Timeout for one request attempt, as a Go duration such as `90s`. Defaults to `60s`. Falls back to `" + EnvTimeout + "`.",
				Optional:    true,
			},
			"tls_spki_sha256": schema.SetAttribute{
				Description: "Pins DSM's certificate by its public key: SHA-256 hashes of the certificate's SubjectPublicKeyInfo, base64-encoded. " +
					"With pins set, DSM is accepted only when its certificate's public key matches one; the CA and hostname are not checked unless `ca_file` is also set, and then both checks apply. " +
					"Conflicts with `insecure_skip_verify`. Falls back to `" + EnvTLSSPKISHA256 + "`, a comma-separated list.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"allow_nas_rebind": schema.BoolAttribute{
				Description: "Every resource is bound to the NAS it was created on or imported from, by DSM's model and serial number, " +
					"and refused when the endpoint reaches another NAS. With `allow_nas_rebind`, such a resource is bound to the NAS " +
					"the endpoint reaches now, with a warning, instead. Set it for one run that refreshes (not `-refresh=false`, which " +
					"saves the new binding only for resources the run changes) after this NAS replaced the old one (a migration, a " +
					"hardware replacement, or a Synology High Availability failover to a node that reports another serial number), then " +
					"remove it. Defaults to `false`. Falls back to `" + EnvAllowNASRebind + "`.",
				Optional: true,
			},
		},
	}
}

// ValidateConfig checks the provider block's own values, without the
// environment and without contacting DSM, so terraform validate reports them.
func (p *synologyProvider) ValidateConfig(ctx context.Context, req provider.ValidateConfigRequest, resp *provider.ValidateConfigResponse) {
	var config synologyProviderModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if hasValue(config.Endpoint) {
		if err := client.CheckEndpoint(config.Endpoint.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("endpoint"), "Invalid endpoint", err.Error())
		}
	}

	if hasValue(config.CAFile) && isTrue(config.InsecureSkipVerify) {
		resp.Diagnostics.AddAttributeError(path.Root("insecure_skip_verify"), "Conflicting TLS settings",
			"ca_file and insecure_skip_verify are mutually exclusive: ca_file verifies DSM against a CA, insecure_skip_verify skips verification.")
	}

	if hasValue(config.Timeout) {
		if _, err := parseTimeout(config.Timeout.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("timeout"), "Invalid timeout", err.Error())
		}
	}

	validatePins(config, &resp.Diagnostics)
}

func (p *synologyProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config synologyProviderModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	refuseUnknown(req.Config.Raw, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	cfg, err := clientConfig(config, p.env, p.version)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Invalid DSM provider configuration", err)
		return
	}

	c, err := client.New(cfg)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Invalid DSM provider configuration", err)
		return
	}

	rebind, err := boolOrEnv(config.AllowNASRebind, p.env, EnvAllowNASRebind)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Invalid DSM provider configuration", err)
		return
	}

	data := &kit.ProviderData{
		Client: c, ReadBackBudget: p.readBackBudget,
		Identify: p.identify(c), AllowNASRebind: rebind,
	}
	resp.DataSourceData = data
	resp.ResourceData = data
	resp.ActionData = data
}

// refuseUnknown reports every attribute of the provider block that is not known
// yet, wholly or in part: an unknown value would read as an empty one, and
// override the attribute's variable with it.
func refuseUnknown(config tftypes.Value, diags *diag.Diagnostics) {
	var attributes map[string]tftypes.Value
	if err := config.As(&attributes); err != nil {
		diags.AddError("Unreadable provider configuration", "The provider block is not an object; this is a provider bug.")
		return
	}

	for _, name := range slices.Sorted(maps.Keys(attributes)) {
		if !attributes[name].IsFullyKnown() {
			diags.AddAttributeError(path.Root(name), "Unknown provider configuration", name+" must be known when the provider is configured.")
		}
	}
}

// families lists every API family's resources and data sources, one line per
// family in name order.
var families = []kit.Family{
	accountpolicy.Family,
	acl.Family,
	apiinfo.Family,
	appportal.Family,
	apppriv.Family,
	certificate.Family,
	configbackup.Family,
	container.Family,
	ddns.Family,
	delegation.Family,
	fileservice.Family,
	filestation.Family,
	group.Family,
	indexing.Family,
	iscsi.Family,
	network.Family,
	nfsprivilege.Family,
	notification.Family,
	pkgcenter.Family,
	power.Family,
	quota.Family,
	region.Family,
	resourcemonitor.Family,
	security.Family,
	share.Family,
	snmp.Family,
	speedlimit.Family,
	storage.Family,
	support.Family,
	systeminfo.Family,
	task.Family,
	terminal.Family,
	universalsearch.Family,
	upgrade.Family,
	user.Family,
	webdsm.Family,
}

func (p *synologyProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	var out []func() datasource.DataSource
	for _, f := range p.families {
		out = append(out, f.DataSources...)
	}

	return out
}

func (p *synologyProvider) Resources(_ context.Context) []func() resource.Resource {
	var out []func() resource.Resource
	for _, f := range p.families {
		for _, r := range f.Resources {
			out = append(out, kit.BindToNAS(r))
		}
	}

	return out
}

func (p *synologyProvider) Actions(_ context.Context) []func() action.Action {
	var out []func() action.Action
	for _, f := range p.families {
		out = append(out, f.Actions...)
	}

	return out
}

// hasValue reports a known string that is not empty: an empty one is unset.
func hasValue(v types.String) bool {
	return kit.Known(v) && v.ValueString() != ""
}

func isTrue(v types.Bool) bool {
	return !v.IsUnknown() && v.ValueBool()
}

func parseTimeout(raw string) (time.Duration, error) {
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, &client.ConfigError{What: strconv.Quote(raw) + " is not a positive Go duration such as 90s"}
	}

	return d, nil
}
