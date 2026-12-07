package security

import (
	"context"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*firewallProfileDataSource)(nil)

// NewFirewallProfileDataSource returns the synology_firewall_profile data
// source.
func NewFirewallProfileDataSource() datasource.DataSource {
	return &firewallProfileDataSource{}
}

type firewallProfileDataSource struct {
	data *kit.ProviderData
}

type firewallProfileModel struct {
	Name     types.String                    `tfsdk:"name"`
	Adapters map[string]firewallAdapterModel `tfsdk:"adapters"`
}

type firewallAdapterModel struct {
	DefaultPolicy types.String        `tfsdk:"default_policy"`
	Rules         []firewallRuleModel `tfsdk:"rules"`
}

type firewallRuleModel struct {
	Name          types.String `tfsdk:"name"`
	Enabled       types.Bool   `tfsdk:"enabled"`
	Log           types.Bool   `tfsdk:"log"`
	Policy        types.String `tfsdk:"policy"`
	PortGroup     types.String `tfsdk:"port_group"`
	Ports         types.String `tfsdk:"ports"`
	PortDirection types.String `tfsdk:"port_direction"`
	Protocol      types.String `tfsdk:"protocol"`
	SourceGroup   types.String `tfsdk:"source_group"`
	Source        types.String `tfsdk:"source"`
}

func (d *firewallProfileDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_firewall_profile"
}

func ruleText(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Computed: true}
}

func (d *firewallProfileDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Reads one firewall profile: its default policy and rules for each adapter. The provider does not change " +
			"firewall profiles. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description: "The profile's name, one `synology_firewall_profiles` lists. An unknown name is an error that names the profiles DSM has.",
				Required:    true,
			},
			"adapters": schema.MapNestedAttribute{
				Description: "The profile's rules by adapter: `global` for rules on every interface, an interface name such as " +
					"`eth0`, or `vpn`.",
				Computed: true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"default_policy": ruleText("What happens to traffic no rule matches: `none` lets it through unless " +
							"another adapter's rules decide, `allow` or `deny`."),
						"rules": schema.ListNestedAttribute{
							Description: "The rules in DSM's order, first match first.",
							Computed:    true,
							NestedObject: schema.NestedAttributeObject{
								Attributes: map[string]schema.Attribute{
									"name":           ruleText("The rule's name, if it has one."),
									"enabled":        schema.BoolAttribute{Description: "Whether the rule is on.", Computed: true},
									"log":            schema.BoolAttribute{Description: "Whether matches are logged.", Computed: true},
									"policy":         ruleText("What the rule does: `allow` or `deny`."),
									"port_group":     ruleText("Which ports it matches: `all`, `service` (built-in services) or `custom`."),
									"ports":          ruleText("The ports or services it matches, as DSM keeps them."),
									"port_direction": ruleText("Whether `ports` are destination (`destination`) or source (`src`) ports."),
									"protocol":       ruleText("The protocol it matches, such as `all`, `tcp` or `udp`."),
									"source_group": ruleText("How it matches sources: `all`, `ip`, `ipset`, `iprange`, `netmask` " +
										"or `geoip`."),
									"source": ruleText("The source addresses, range, subnet or countries it matches, as DSM keeps them."),
								},
							},
						},
					},
				},
			},
		},
	}
}

func (d *firewallProfileDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func (d *firewallProfileDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var config firewallProfileModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := d.data.Client
	name := config.Name.ValueString()

	// Absence is decided from the list, not from the code get answers.
	names, err := dsmsecurity.ProfileNames(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM firewall profiles", err)
		return
	}

	found := false

	for _, n := range names {
		found = found || n == name
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "No such firewall profile",
			"DSM has no firewall profile "+quote(name)+"; it has "+strings.Join(quoteAll(names), ", ")+".")

		return
	}

	p, err := dsmsecurity.GetProfile(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM firewall profile", err)
		return
	}

	state := firewallProfileModel{Name: config.Name, Adapters: map[string]firewallAdapterModel{}}

	for adapter, pa := range p.Adapters {
		rules := make([]firewallRuleModel, 0, len(pa.Rules))
		for _, r := range pa.Rules {
			rules = append(rules, firewallRuleModel{
				Name:          types.StringPointerValue(r.Name),
				Enabled:       types.BoolPointerValue(r.Enabled),
				Log:           types.BoolPointerValue(r.Log),
				Policy:        types.StringPointerValue(r.Policy),
				PortGroup:     types.StringPointerValue(r.PortGroup),
				Ports:         types.StringPointerValue(r.Ports),
				PortDirection: types.StringPointerValue(r.PortDirection),
				Protocol:      types.StringPointerValue(r.Protocol),
				SourceGroup:   types.StringPointerValue(r.SourceGroup),
				Source:        types.StringPointerValue(r.Source),
			})
		}

		state.Adapters[adapter] = firewallAdapterModel{DefaultPolicy: types.StringPointerValue(pa.DefaultPolicy), Rules: rules}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func quote(s string) string { return strconv.Quote(s) }

func quoteAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, quote(s))
	}

	if len(out) == 0 {
		return []string{"none"}
	}

	return out
}
