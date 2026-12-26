package container

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*containerNetworkResource)(nil)
	_ resource.ResourceWithImportState    = (*containerNetworkResource)(nil)
	_ resource.ResourceWithIdentity       = (*containerNetworkResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*containerNetworkResource)(nil)
	_ resource.ResourceWithValidateConfig = (*containerNetworkResource)(nil)
)

const networkKind = "Docker network"

// networkName is what Container Manager accepts as a network name.
var networkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// NewContainerNetworkResource returns the synology_container_network
// resource.
func NewContainerNetworkResource() resource.Resource {
	return &containerNetworkResource{}
}

type containerNetworkResource struct {
	data *kit.ProviderData
}

type containerNetworkResourceModel struct {
	ID                 types.String `tfsdk:"id"`
	Name               types.String `tfsdk:"name"`
	Subnet             types.String `tfsdk:"subnet"`
	Gateway            types.String `tfsdk:"gateway"`
	IPRange            types.String `tfsdk:"ip_range"`
	EnableIPv6         types.Bool   `tfsdk:"enable_ipv6"`
	IPv6Subnet         types.String `tfsdk:"ipv6_subnet"`
	IPv6Gateway        types.String `tfsdk:"ipv6_gateway"`
	IPv6IPRange        types.String `tfsdk:"ipv6_ip_range"`
	Containers         types.Set    `tfsdk:"containers"`
	AttachedContainers types.Set    `tfsdk:"attached_containers"`
	Driver             types.String `tfsdk:"driver"`
}

type containerNetworkIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *containerNetworkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_network"
}

func (r *containerNetworkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	replaceString := []planmodifier.String{stringplanmodifier.RequiresReplace()}

	resp.Schema = schema.Schema{
		Description: "A Docker bridge network of Container Manager (Container Manager > Network), for compose projects to use as an " +
			"`external` network. Only `containers` changes in place; every other change replaces the network. Creating refuses a network " +
			"that already exists, compose-made ones included (import it instead). Deleting, and so replacing, refuses while containers " +
			"the resource does not manage are connected (those `attached_containers` lists and `containers` does not): stop or delete " +
			"their projects first. Macvlan networks are not offered, because Container Manager cannot create them or read their parent " +
			"interface back; declare them in a compose project instead. Docker routes the network's subnet into the bridge on DSM, so " +
			"keep it clear of the networks you reach DSM from: DSM's replies to an overlapping one no longer arrive.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "Docker's id for the network. The provider refuses to change or delete a network whose id differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description:   "Network name: letters, digits, `_`, `.` and `-`, starting with a letter or digit. Changing it replaces the network.",
				Required:      true,
				PlanModifiers: replaceString,
			},
			"subnet": schema.StringAttribute{
				Description: "IPv4 subnet in CIDR notation, such as `198.51.100.0/24`; set it together with `gateway`. Unset, Docker picks " +
					"a free subnet, shown here after create. Changing it replaces the network.",
				Optional:      true,
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"gateway": schema.StringAttribute{
				Description: "IPv4 gateway inside `subnet`, such as `198.51.100.1`; set it together with `subnet`. Changing it replaces the network.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace(),
				},
			},
			"ip_range": schema.StringAttribute{
				Description:   "The part of `subnet` Docker hands addresses out of, in CIDR notation, such as `198.51.100.128/25`. Unset, the whole subnet. Changing it replaces the network.",
				Optional:      true,
				PlanModifiers: replaceString,
			},
			"enable_ipv6": schema.BoolAttribute{
				Description:   "Whether the network has IPv6; then set `ipv6_subnet`. Defaults to false. Changing it replaces the network.",
				Optional:      true,
				Computed:      true,
				Default:       booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"ipv6_subnet": schema.StringAttribute{
				Description:   "IPv6 subnet in CIDR notation, such as `2001:db8:1::/64`. Required with `enable_ipv6`. Changing it replaces the network.",
				Optional:      true,
				PlanModifiers: replaceString,
			},
			"ipv6_gateway": schema.StringAttribute{
				Description:   "IPv6 gateway inside `ipv6_subnet`, such as `2001:db8:1::1`. Unset, DSM lists none. Changing it replaces the network.",
				Optional:      true,
				PlanModifiers: replaceString,
			},
			"ipv6_ip_range": schema.StringAttribute{
				Description:   "The part of `ipv6_subnet` Docker hands addresses out of. Unset, the whole subnet. Changing it replaces the network.",
				Optional:      true,
				PlanModifiers: replaceString,
			},
			"containers": schema.SetAttribute{
				Description: "Names of the containers the resource connects to the network. Set, it is the complete list: the provider " +
					"connects and disconnects containers to match. A container connected elsewhere, such as by a compose project that uses " +
					"the network, is never added to it: the plan shows it leaving `attached_containers`, and only the apply of that plan " +
					"disconnects it. Unset, membership is not managed: leave it unset for a network compose projects use as `external`. " +
					"The containers must exist.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"attached_containers": schema.SetAttribute{
				Description: "Names of the containers connected to the network, as DSM lists them, whoever connected them. While " +
					"`containers` is set, a name here that `containers` lacks was connected outside Terraform: the plan shows it removed, " +
					"and destroying or replacing the network is refused while it stays connected.",
				ElementType: types.StringType,
				Computed:    true,
			},
			"driver": schema.StringAttribute{
				Description:   "Docker's network driver: always `bridge` for a network this resource creates.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *containerNetworkResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{Description: "Network name.", RequiredForImport: true},
		},
	}
}

func (r *containerNetworkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *containerNetworkResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config containerNetworkResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	check := networkChecker{diags: &resp.Diagnostics}

	if v := config.Name; kit.Known(v) && !networkName.MatchString(v.ValueString()) {
		check.error("name", "Invalid network name", "Network names use letters, digits, \"_\", \".\" and \"-\", and start with a letter or digit.")
	}

	subnet := check.subnet(config.Subnet, ipv4, "subnet")
	ipv6Subnet := check.subnet(config.IPv6Subnet, ipv6, "ipv6_subnet")

	check.gatewayInSubnet(config.Gateway, subnet, ipv4, "gateway")
	check.rangeInSubnet(config.IPRange, subnet, ipv4, "ip_range")
	check.gatewayInSubnet(config.IPv6Gateway, ipv6Subnet, ipv6, "ipv6_gateway")
	check.rangeInSubnet(config.IPv6IPRange, ipv6Subnet, ipv6, "ipv6_ip_range")

	// An unknown value, such as every input variable during terraform
	// validate, may turn out null: a rule waits until its values are known.
	if (kit.Known(config.Subnet) && config.Gateway.IsNull()) || (config.Subnet.IsNull() && kit.Known(config.Gateway)) {
		check.error("gateway", "Set subnet and gateway together",
			"DSM ignores a subnet without a gateway and picks one itself. Set both, or neither to let Docker pick a subnet.")
	}

	if kit.Known(config.IPRange) && config.Subnet.IsNull() {
		check.error("ip_range", "ip_range needs a subnet", "Set subnet and gateway with ip_range.")
	}

	switch {
	case config.EnableIPv6.IsUnknown():
	case config.EnableIPv6.ValueBool() && config.IPv6Subnet.IsNull():
		// DSM refuses such a network (1802).
		check.error("enable_ipv6", "IPv6 needs a subnet", "Set ipv6_subnet with enable_ipv6 = true.")
	case !config.EnableIPv6.ValueBool() && (kit.Known(config.IPv6Subnet) || kit.Known(config.IPv6Gateway) || kit.Known(config.IPv6IPRange)):
		check.error("enable_ipv6", "IPv6 settings without IPv6", "Set enable_ipv6 = true to use ipv6_subnet, ipv6_gateway and ipv6_ip_range.")
	}
}

// networkChecker checks the addresses of a network's configuration and reports
// each problem on its attribute.
type networkChecker struct {
	diags *diag.Diagnostics
}

func (c networkChecker) error(name, summary, detail string) {
	c.diags.AddAttributeError(tfpath.Root(name), summary, detail)
}

// subnet checks a configured subnet: a prefix of the family. It returns nil while there is none to check others against.
func (c networkChecker) subnet(v types.String, f ipFamily, name string) *netip.Prefix {
	if !kit.Known(v) {
		return nil
	}

	p, ok := f.parsePrefix(v.ValueString())
	if !ok {
		c.error(name, "Invalid "+name, fmt.Sprintf("%s must be an %s network in CIDR notation, such as %s.", name, f.name, f.example))
		return nil
	}

	return &p
}

// gatewayInSubnet checks a configured gateway, and that it lies in subnet.
func (c networkChecker) gatewayInSubnet(v types.String, subnet *netip.Prefix, f ipFamily, name string) {
	if !kit.Known(v) {
		return
	}

	a, ok := f.parseAddr(v.ValueString())

	switch {
	case !ok:
		c.error(name, "Invalid "+name, fmt.Sprintf("%s must be an %s address.", name, f.name))
	case subnet != nil && !subnet.Contains(a):
		c.error(name, name+" outside the subnet", fmt.Sprintf("%s %s does not lie in %s.", name, a, subnet))
	}
}

// rangeInSubnet checks a configured range, and that it lies in subnet.
func (c networkChecker) rangeInSubnet(v types.String, subnet *netip.Prefix, f ipFamily, name string) {
	if !kit.Known(v) {
		return
	}

	p, ok := f.parsePrefix(v.ValueString())

	switch {
	case !ok:
		c.error(name, "Invalid "+name, fmt.Sprintf("%s must be an %s range in CIDR notation.", name, f.name))
	case subnet != nil && !prefixWithin(p, *subnet):
		c.error(name, name+" outside the subnet", fmt.Sprintf("%s %s does not lie in %s.", name, p, subnet))
	}
}

func (r *containerNetworkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// A destroy is checked in Delete: a compose project destroyed earlier in
	// the same apply may free the network.
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state containerNetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if replacesNetwork(plan, state) {
		attached := kit.SetStrings(ctx, state.AttachedContainers, &resp.Diagnostics)

		if others := unmanagedMembers(ctx, state.Containers, attached, &resp.Diagnostics); len(others) > 0 {
			resp.Diagnostics.AddWarning("The replacement will be refused while containers are connected",
				fmt.Sprintf("Network %q has %s that the resource does not manage: %s. Deleting it, the first half of the replacement, is "+
					"refused unless their projects disconnect them earlier in the same apply.", state.Name.ValueString(), containerCount(len(others)), strings.Join(others, ", ")))
		}

		return
	}

	// The members after the update are exactly the configured ones, so a
	// container connected outside Terraform shows leaving the list.
	if kit.Known(plan.Containers) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, tfpath.Root("attached_containers"), plan.Containers)...)
	}
}

// replacesNetwork reports whether the plan replaces the network: any attribute
// other than containers changes, an unknown value counting as a change, as
// the attributes' RequiresReplace has it.
func replacesNetwork(plan, state containerNetworkResourceModel) bool {
	return !plan.Name.Equal(state.Name) || !plan.Subnet.Equal(state.Subnet) || !plan.Gateway.Equal(state.Gateway) ||
		!plan.IPRange.Equal(state.IPRange) || !plan.EnableIPv6.Equal(state.EnableIPv6) || !plan.IPv6Subnet.Equal(state.IPv6Subnet) ||
		!plan.IPv6Gateway.Equal(state.IPv6Gateway) || !plan.IPv6IPRange.Equal(state.IPv6IPRange)
}

// unmanagedMembers returns the attached containers that managed, the
// resource's containers, does not list: every one while it is unset.
func unmanagedMembers(ctx context.Context, managed types.Set, attached []string, diags *diag.Diagnostics) []string {
	return without(attached, kit.SetStrings(ctx, managed, diags))
}

func containerCount(n int) string {
	if n == 1 {
		return "1 connected container"
	}

	return fmt.Sprintf("%d connected containers", n)
}

func (r *containerNetworkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan containerNetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := plan.Name.ValueString()
	budget := r.data.Budget(readBackBudget)

	if _, exists, err := dsmcontainer.FindNetwork(ctx, c, name); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker networks before create", err)
		return
	} else if exists {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Docker network already exists",
			fmt.Sprintf("DSM already has a network named %q, possibly made by a compose project. The provider never adopts an existing network; import it with an import block instead.", name))
		return
	}

	spec := dsmcontainer.NetworkSpec{
		Name: name, Subnet: plan.Subnet.ValueString(), Gateway: plan.Gateway.ValueString(), IPRange: plan.IPRange.ValueString(),
		IPv6: plan.EnableIPv6.ValueBool(), IPv6Subnet: plan.IPv6Subnet.ValueString(), IPv6Gateway: plan.IPv6Gateway.ValueString(),
		IPv6IPRange: plan.IPv6IPRange.ValueString(),
	}

	if err := dsmcontainer.CreateNetwork(ctx, c, spec); err != nil {
		switch code := client.ErrorCode(err); {
		case code == dsmcontainer.CodeNetworkExists:
			resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Docker network already exists",
				fmt.Sprintf("A network named %q appeared in DSM while this one was being created. The provider never adopts an existing network; import it with an import block instead.", name))
		case code == dsmcontainer.CodeNetworkOverlap:
			resp.Diagnostics.AddAttributeError(tfpath.Root("subnet"), "Subnet overlaps another network",
				fmt.Sprintf("Subnet %s overlaps the subnet of another Docker network on DSM; choose one that does not.", spec.Subnet))
		case client.OutcomeUnknown(err):
			if n, found, readErr := dsmcontainer.FindNetwork(ctx, c, name); readErr == nil && found {
				r.save(ctx, &resp.State, resp.Identity, plan, n, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, networkKind, name, false)
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM Docker network", err)
		default:
			kit.AddError(&resp.Diagnostics, "Creating DSM Docker network", err)
		}

		return
	}

	var created dsmcontainer.Network

	shown, err := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		n, found, err := dsmcontainer.FindNetwork(ctx, c, name)
		created = n

		return found, err
	})

	switch {
	case err != nil:
		kit.CreatedUnread(&resp.Diagnostics, networkKind, name, err)
		return
	case !shown:
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it", fmt.Sprintf("Network %q is not listed.", name))
		return
	}

	if differs := networkDiffers(plan, created); differs != "" {
		r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)
		kit.NotStored(&resp.Diagnostics, networkKind, differs, false)

		return
	}

	if !plan.Containers.IsNull() {
		// A container connected since the create stays: the plan never
		// showed it, so only a later plan's apply disconnects it.
		want := union(kit.SetStrings(ctx, plan.Containers, &resp.Diagnostics), created.Containers)
		if !slices.Equal(want, created.Containers) && !r.setMembers(ctx, c, name, want, &created, &resp.Diagnostics) {
			r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)
			resp.Diagnostics.AddError("Docker network saved as tainted",
				fmt.Sprintf("Network %q was created, but its containers could not be connected. It is saved as tainted, and the next apply replaces it.", name))

			return
		}
	}

	r.save(ctx, &resp.State, resp.Identity, plan, created, &resp.Diagnostics)
}

// networkDiffers names the configured settings DSM lists differently, or "".
func networkDiffers(plan containerNetworkResourceModel, n dsmcontainer.Network) string {
	var fields []string

	check := func(name string, ok bool) {
		if !ok {
			fields = append(fields, name)
		}
	}

	same := func(v types.String, got string, equal func(a, b string) bool) bool {
		return !kit.Known(v) || equal(v.ValueString(), got)
	}

	// A range left unset is the whole subnet, which DSM lists as none.
	sameRange := func(v types.String, got string) bool {
		return same(v, got, equalPrefix) && (kit.Known(v) || got == "")
	}

	check("subnet", same(plan.Subnet, n.Subnet, equalPrefix))
	check("gateway", same(plan.Gateway, n.Gateway, equalAddr))
	check("ip_range", sameRange(plan.IPRange, n.IPRange))
	check("enable_ipv6", plan.EnableIPv6.ValueBool() == n.IPv6)
	check("ipv6_subnet", same(plan.IPv6Subnet, dsm.Deref(n.IPv6Subnet), equalPrefix))
	check("ipv6_gateway", same(plan.IPv6Gateway, dsm.Deref(n.IPv6Gateway), equalAddr))
	check("ipv6_ip_range", sameRange(plan.IPv6IPRange, dsm.Deref(n.IPv6IPRange)))

	return strings.Join(fields, ", ")
}

// setMembers makes want the network's member list and waits until DSM lists
// exactly it; current receives the network as last read. When DSM does not get
// there, it reports the containers that differ.
func (r *containerNetworkResource) setMembers(ctx context.Context, c *client.Client, name string, want []string, current *dsmcontainer.Network, diags *diag.Diagnostics) bool {
	read := false

	if kit.Settle(ctx, diags, kit.Write{
		Summary: "Changing the containers of DSM Docker network",
		Err:     dsmcontainer.SetNetworkContainers(ctx, c, name, want),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			n, found, err := dsmcontainer.FindNetwork(ctx, c, name)
			if err != nil || !found {
				return false, err
			}

			*current, read = n, true

			return slices.Equal(n.Containers, want), nil
		},
		NotStored: fmt.Sprintf("Network %q does not list exactly the configured containers.", name),
	}) {
		return true
	}

	if !read {
		return false
	}

	var differs []string

	if missing := without(want, current.Containers); len(missing) > 0 {
		differs = append(differs, "did not connect "+strings.Join(missing, ", "))
	}

	if extra := without(current.Containers, want); len(extra) > 0 {
		differs = append(differs, "did not disconnect "+strings.Join(extra, ", "))
	}

	if len(differs) > 0 {
		diags.AddError("Containers of the Docker network differ", fmt.Sprintf("On network %q, DSM %s.", name, strings.Join(differs, " and ")))
	}

	return false
}

func (r *containerNetworkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state containerNetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	n, found, err := dsmcontainer.FindNetwork(ctx, r.data.Client, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker network", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if kit.Known(state.ID) && n.ID != state.ID.ValueString() {
		resp.Diagnostics.AddError("Docker network was replaced outside Terraform", kit.ReplacedDetail(networkKind, name, "id", n.ID, state.ID.ValueString()))
		return
	}

	// An import has only the name: every setting is taken from DSM.
	if state.ID.IsNull() {
		state.IPRange = orNull(n.IPRange)
		state.EnableIPv6 = types.BoolValue(n.IPv6)
		state.IPv6Subnet = orNull(dsm.Deref(n.IPv6Subnet))
		state.IPv6Gateway = orNull(dsm.Deref(n.IPv6Gateway))
		state.IPv6IPRange = orNull(dsm.Deref(n.IPv6IPRange))
		state.Containers = types.SetNull(types.StringType)
	}

	r.save(ctx, &resp.State, resp.Identity, state, n, &resp.Diagnostics)
}

func (r *containerNetworkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state containerNetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	n, ok := boundNetwork(ctx, c, state, &resp.Diagnostics)
	if !ok {
		return
	}

	if !plan.Containers.IsNull() {
		want := kit.SetStrings(ctx, plan.Containers, &resp.Diagnostics)
		planned := kit.SetStrings(ctx, state.AttachedContainers, &resp.Diagnostics)

		// The list is authoritative, but the plan showed only the members
		// DSM listed then: one connected since is not disconnected.
		if unplanned := without(without(n.Containers, want), planned); len(unplanned) > 0 {
			r.save(ctx, &resp.State, resp.Identity, state, n, &resp.Diagnostics)
			resp.Diagnostics.AddError("Containers were connected after the plan",
				fmt.Sprintf("Network %q has %s that the plan did not show: %s. The provider disconnects only what a plan showed; run "+
					"terraform apply again to see them in the plan.", name, containerCount(len(unplanned)), strings.Join(unplanned, ", ")))

			return
		}

		if !slices.Equal(n.Containers, want) && !r.setMembers(ctx, c, name, want, &n, &resp.Diagnostics) {
			// Managed now: what DSM lists of the members the plan or the
			// prior state managed; save keeps those DSM lists.
			plan.Containers = kit.StringSet(union(want, kit.SetStrings(ctx, state.Containers, &resp.Diagnostics)))
		}
	}

	r.save(ctx, &resp.State, resp.Identity, plan, n, &resp.Diagnostics)
}

func (r *containerNetworkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state containerNetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := state.Name.ValueString()

	n, found, err := dsmcontainer.FindNetwork(ctx, c, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker network before delete", err)
		return
	}

	if !found {
		return
	}

	if !kit.Known(state.ID) || n.ID != state.ID.ValueString() {
		resp.Diagnostics.AddError("Docker network was replaced outside Terraform", kit.ReplacedDetail(networkKind, name, "id", n.ID, state.ID.ValueString()))
		return
	}

	// Only the containers state lists as managed are disconnected, also
	// for a replacement.
	if others := unmanagedMembers(ctx, state.Containers, n.Containers, &resp.Diagnostics); len(others) > 0 {
		resp.Diagnostics.AddError("Containers are connected to the Docker network",
			fmt.Sprintf("Network %q has %s that the resource does not manage: %s. The provider disconnects only the containers in "+
				"containers, and Docker refuses to remove a network others are connected to: delete or change the compose projects "+
				"that use it first, or add them to containers and apply.", name, containerCount(len(others)), strings.Join(others, ", ")))

		return
	}

	if len(n.Containers) > 0 && !r.setMembers(ctx, c, name, []string{}, &n, &resp.Diagnostics) {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM Docker network",
		Err:     dsmcontainer.RemoveNetwork(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmcontainer.FindNetwork(ctx, c, name)
			return !found, err
		},
		AlreadyDone: func(err error) bool {
			var removeErr *dsmcontainer.RemoveError
			return errors.As(err, &removeErr) && removeErr.NotFound()
		},
		NotStored: fmt.Sprintf("Network %q is still listed.", name),
	})
}

func (r *containerNetworkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, tfpath.Root("name"), tfpath.Root("name"), req, resp)
}

// boundNetwork reads the network before an update and refuses one that is gone
// or replaced.
func boundNetwork(ctx context.Context, c *client.Client, state containerNetworkResourceModel, diags *diag.Diagnostics) (dsmcontainer.Network, bool) {
	name := state.Name.ValueString()

	n, found, err := dsmcontainer.FindNetwork(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM Docker network before update", err)
	case !found:
		diags.AddError("Docker network is missing on DSM", fmt.Sprintf("DSM no longer lists network %q. Refresh to see what Terraform plans next.", name))
	case n.ID != state.ID.ValueString():
		diags.AddError("Docker network was replaced outside Terraform", kit.ReplacedDetail(networkKind, name, "id", n.ID, state.ID.ValueString()))
	default:
		return n, true
	}

	return n, false
}

// save writes n to state and identity with m's configuration. A managed
// member list keeps only the members DSM still lists, so a container
// disconnected outside Terraform shows as a diff; one connected outside
// Terraform shows in attached_containers only, never as managed.
func (r *containerNetworkResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerNetworkResourceModel, n dsmcontainer.Network, diags *diag.Diagnostics) {
	m.ID = types.StringValue(n.ID)
	m.Name = types.StringValue(n.Name)
	m.Subnet = types.StringValue(n.Subnet)
	m.Gateway = types.StringValue(n.Gateway)
	m.Driver = types.StringValue(n.Driver)
	m.AttachedContainers = kit.StringSet(n.Containers)

	m.EnableIPv6 = types.BoolValue(n.IPv6)
	m.IPRange = configuredOr(m.IPRange, n.IPRange, equalPrefix)
	m.IPv6Subnet = configuredOr(m.IPv6Subnet, dsm.Deref(n.IPv6Subnet), equalPrefix)
	m.IPv6Gateway = configuredOr(m.IPv6Gateway, dsm.Deref(n.IPv6Gateway), equalAddr)
	m.IPv6IPRange = configuredOr(m.IPv6IPRange, dsm.Deref(n.IPv6IPRange), equalPrefix)

	if kit.Known(m.Containers) {
		var kept []string

		for _, c := range kit.SetStrings(ctx, m.Containers, diags) {
			if slices.Contains(n.Containers, c) {
				kept = append(kept, c)
			}
		}

		m.Containers = kit.StringSet(kept)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, containerNetworkIdentityModel{Name: types.StringValue(n.Name)})...)
	}
}

// configuredOr is v while DSM lists the same value, however it writes it, and
// what DSM lists otherwise, null for none.
func configuredOr(v types.String, listed string, equal func(a, b string) bool) types.String {
	if kit.Known(v) && equal(v.ValueString(), listed) {
		return v
	}

	return orNull(listed)
}
