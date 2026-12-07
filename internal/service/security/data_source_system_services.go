package security

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var _ datasource.DataSourceWithConfigure = (*systemServicesDataSource)(nil)

// NewSystemServicesDataSource returns the synology_system_services data
// source.
func NewSystemServicesDataSource() datasource.DataSource {
	return &systemServicesDataSource{}
}

type systemServicesDataSource struct {
	data *kit.ProviderData
}

type systemServicesModel struct {
	Services []systemServiceModel `tfsdk:"services"`
	Ports    []systemPortModel    `tfsdk:"ports"`
}

type systemServiceModel struct {
	ID      types.String `tfsdk:"id"`
	NameKey types.String `tfsdk:"name_key"`
	Status  types.String `tfsdk:"status"`
	Enabled types.Bool   `tfsdk:"enabled"`
	Active  types.Bool   `tfsdk:"active"`
}

type systemPortModel struct {
	ID               types.String   `tfsdk:"id"`
	Name             types.String   `tfsdk:"name"`
	Description      types.String   `tfsdk:"description"`
	Protocol         types.String   `tfsdk:"protocol"`
	DestinationPorts []types.String `tfsdk:"destination_ports"`
	SourcePorts      []types.String `tfsdk:"source_ports"`
}

func (d *systemServicesDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_system_services"
}

func computedText(desc string) schema.StringAttribute {
	return schema.StringAttribute{Description: desc, Computed: true}
}

func (d *systemServicesDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Lists DSM's system services with their state, and DSM's port table: the ports each built-in service and " +
			"installed package listens on, as the firewall's service picker shows them. The two lists are separate: DSM keys " +
			"them differently. A field DSM does not return is null.",
		Attributes: map[string]schema.Attribute{
			"services": schema.ListNestedAttribute{
				Description: "System services, sorted by id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":       computedText("DSM's id for the service, such as `ssh-shell` or `nfs-server`."),
						"name_key": computedText("DSM's string key for the service's display name, such as `tree:leaf_ftp`."),
						"status": computedText("DSM's start setting for the service: `enabled`, `disabled`, or `static` for " +
							"one DSM starts as needed."),
						"enabled": schema.BoolAttribute{Description: "Whether `status` is `enabled`.", Computed: true},
						"active":  schema.BoolAttribute{Description: "Whether the service runs now.", Computed: true},
					},
				},
			},
			"ports": schema.ListNestedAttribute{
				Description: "DSM's port table, sorted by id.",
				Computed:    true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id":          computedText("DSM's id for the entry, such as `dms_https` or `cifs`."),
						"name":        computedText("The entry's name, such as `DSM (HTTPS)`."),
						"description": computedText("What uses the ports."),
						"protocol":    computedText("The protocol: `tcp`, `udp` or `all`."),
						"destination_ports": schema.ListAttribute{
							Description: "Destination ports and ranges, such as `873` or `3240-3259`.",
							ElementType: types.StringType,
							Computed:    true,
						},
						"source_ports": schema.ListAttribute{
							Description: "Source ports and ranges; null when DSM gives none.",
							ElementType: types.StringType,
							Computed:    true,
						},
					},
				},
			},
		},
	}
}

func (d *systemServicesDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	d.data = data
}

func optionalStrings(in []string) []types.String {
	if in == nil {
		return nil
	}

	return stringValues(in)
}

func (d *systemServicesDataSource) Read(ctx context.Context, _ datasource.ReadRequest, resp *datasource.ReadResponse) {
	c := d.data.Client

	services, err := dsmsecurity.Services(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM system services", err)
		return
	}

	ports, err := dsmsecurity.Ports(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM port table", err)
		return
	}

	state := systemServicesModel{Services: make([]systemServiceModel, 0, len(services)), Ports: make([]systemPortModel, 0, len(ports))}

	for _, s := range services {
		m := systemServiceModel{
			ID: types.StringValue(s.ID), NameKey: types.StringPointerValue(s.NameKey), Status: types.StringPointerValue(s.EnableStatus),
			Enabled: types.BoolNull(), Active: types.BoolNull(),
		}

		if s.EnableStatus != nil {
			m.Enabled = types.BoolValue(*s.EnableStatus == "enabled")
		}

		if s.ActiveStatus != nil {
			m.Active = types.BoolValue(*s.ActiveStatus == "active")
		}

		state.Services = append(state.Services, m)
	}

	for _, p := range ports {
		state.Ports = append(state.Ports, systemPortModel{
			ID: types.StringValue(p.ID), Name: types.StringPointerValue(p.Name), Description: types.StringPointerValue(p.Description),
			Protocol: types.StringPointerValue(p.Protocol), DestinationPorts: optionalStrings(p.Destination), SourcePorts: optionalStrings(p.Source),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}
