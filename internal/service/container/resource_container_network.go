package container

import (
	"context"
	"errors"
	"fmt"
	"net"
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
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	dsmnetwork "github.com/emberstack/terraform-provider-synology/internal/dsm/network"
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
			"interface back; declare them in a compose project instead. A subnet that overlaps the network of one of DSM's own " +
			"interfaces captures the replies to it and cuts access to DSM, so creating refuses one, at plan time when the subnet is " +
			"known; the provider cannot see the networks you reach DSM from through a router or VPN, so keep the subnet clear of those too.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "Docker's id for the network. The provider refuses to change or delete a network whose id differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{
				Description: "Network name: letters, digits, `_`, `.` and `-`, starting with a letter or digit. `bridge`, `host` and `none` " +
					"are Docker's own. Changing it replaces the network.",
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
				Description:   "Whether the network has IPv6; then set `ipv6_subnet` and `ipv6_gateway`. Defaults to false. Changing it replaces the network.",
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
				Description:   "IPv6 gateway inside `ipv6_subnet`, such as `2001:db8:1::1`. Required with `enable_ipv6`. Changing it replaces the network.",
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

	attrErr := func(name, summary, detail string) {
		resp.Diagnostics.AddAttributeError(tfpath.Root(name), summary, detail)
	}

	if v := config.Name; known(v) {
		switch name := v.ValueString(); {
		case !networkName.MatchString(name):
			attrErr("name", "Invalid network name", "Network names use letters, digits, \"_\", \".\" and \"-\", and start with a letter or digit.")
		case dsmcontainer.BuiltinNetwork(name):
			attrErr("name", "Docker's own network", fmt.Sprintf("%q is a network Docker makes itself; it cannot be created or managed.", name))
		}
	}

	subnet, subnetOK := netPrefix(config.Subnet, true, "subnet", attrErr)
	ipv6Subnet, ipv6SubnetOK := netPrefix(config.IPv6Subnet, false, "ipv6_subnet", attrErr)

	if config.Subnet.IsNull() != config.Gateway.IsNull() {
		attrErr("gateway", "Set subnet and gateway together",
			"DSM ignores a subnet without a gateway and picks one itself. Set both, or neither to let Docker pick a subnet.")
	}

	if !config.IPRange.IsNull() && config.Subnet.IsNull() {
		attrErr("ip_range", "ip_range needs a subnet", "Set subnet and gateway with ip_range.")
	}

	inside(config.Gateway, subnet, subnetOK, true, "gateway", attrErr)
	insidePrefix(config.IPRange, subnet, subnetOK, true, "ip_range", attrErr)
	inside(config.IPv6Gateway, ipv6Subnet, ipv6SubnetOK, false, "ipv6_gateway", attrErr)
	insidePrefix(config.IPv6IPRange, ipv6Subnet, ipv6SubnetOK, false, "ipv6_ip_range", attrErr)

	ipv6 := config.EnableIPv6
	switch {
	case ipv6.IsUnknown():
	case ipv6.ValueBool() && (config.IPv6Subnet.IsNull() || config.IPv6Gateway.IsNull()):
		attrErr("enable_ipv6", "IPv6 needs a subnet and gateway", "Set ipv6_subnet and ipv6_gateway with enable_ipv6 = true.")
	case !ipv6.ValueBool() && (!config.IPv6Subnet.IsNull() || !config.IPv6Gateway.IsNull() || !config.IPv6IPRange.IsNull()):
		attrErr("enable_ipv6", "IPv6 settings without IPv6", "Set enable_ipv6 = true to use ipv6_subnet, ipv6_gateway and ipv6_ip_range.")
	}
}

// netPrefix checks a configured subnet: a prefix of the right family that is
// its own network address.
func netPrefix(v types.String, v4 bool, name string, attrErr func(string, string, string)) (prefix netip.Prefix, ok bool) {
	if !known(v) {
		return prefix, false
	}

	p, ok := cidr(v.ValueString(), v4)
	if !ok {
		attrErr(name, "Invalid "+name, fmt.Sprintf("%s must be an %s network in CIDR notation, such as %s, with no host bits set.", name, family(v4), example(v4)))
	}

	return p, ok
}

func family(v4 bool) string {
	if v4 {
		return "IPv4"
	}

	return "IPv6"
}

func example(v4 bool) string {
	if v4 {
		return "198.51.100.0/24"
	}

	return "2001:db8:1::/64"
}

// inside checks that a configured address lies in subnet.
func inside(v types.String, subnet netip.Prefix, subnetOK, v4 bool, name string, attrErr func(string, string, string)) {
	if !known(v) {
		return
	}

	a, ok := address(v.ValueString(), v4)

	switch {
	case !ok:
		attrErr(name, "Invalid "+name, fmt.Sprintf("%s must be an %s address.", name, family(v4)))
	case subnetOK && !subnet.Contains(a):
		attrErr(name, name+" outside the subnet", fmt.Sprintf("%s %s does not lie in %s.", name, a, subnet))
	}
}

// insidePrefix checks that a configured range lies in subnet.
func insidePrefix(v types.String, subnet netip.Prefix, subnetOK, v4 bool, name string, attrErr func(string, string, string)) {
	if !known(v) {
		return
	}

	p, ok := cidr(v.ValueString(), v4)

	switch {
	case !ok:
		attrErr(name, "Invalid "+name, fmt.Sprintf("%s must be an %s range in CIDR notation, with no host bits set.", name, family(v4)))
	case subnetOK && !within(p, subnet):
		attrErr(name, name+" outside the subnet", fmt.Sprintf("%s %s does not lie in %s.", name, p, subnet))
	}
}

func (r *containerNetworkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// A destroy is checked in Delete: a compose project destroyed earlier in
	// the same apply may free the network.
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan containerNetworkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.State.Raw.IsNull() {
		r.checkLockout(ctx, plan, &resp.Diagnostics)
		return
	}

	var state containerNetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if replaces(plan, state) {
		r.checkLockout(ctx, plan, &resp.Diagnostics)

		if others := outside(ctx, state, &resp.Diagnostics); len(others) > 0 {
			resp.Diagnostics.AddWarning("The replacement will be refused while containers are connected",
				fmt.Sprintf("Network %q has %s that the resource does not manage: %s. Deleting it, the first half of the replacement, is "+
					"refused unless their projects disconnect them earlier in the same apply.", state.Name.ValueString(), containerCount(len(others)), strings.Join(others, ", ")))
		}

		return
	}

	// The members after the update are exactly the configured ones, so a
	// container connected outside Terraform shows leaving the list.
	if !plan.Containers.IsNull() && !plan.Containers.IsUnknown() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, tfpath.Root("attached_containers"), plan.Containers)...)
	}
}

// replaces reports whether the plan replaces the network: any attribute
// other than containers changes, an unknown value counting as a change, as
// the attributes' RequiresReplace has it.
func replaces(plan, state containerNetworkResourceModel) bool {
	return !plan.Name.Equal(state.Name) || !plan.Subnet.Equal(state.Subnet) || !plan.Gateway.Equal(state.Gateway) ||
		!plan.IPRange.Equal(state.IPRange) || !plan.EnableIPv6.Equal(state.EnableIPv6) || !plan.IPv6Subnet.Equal(state.IPv6Subnet) ||
		!plan.IPv6Gateway.Equal(state.IPv6Gateway) || !plan.IPv6IPRange.Equal(state.IPv6IPRange)
}

// outside returns the connected containers the state does not manage: every
// one while containers is unset.
func outside(ctx context.Context, state containerNetworkResourceModel, diags *diag.Diagnostics) []string {
	managed := setStrings(ctx, state.Containers, diags)

	var others []string

	for _, m := range setStrings(ctx, state.AttachedContainers, diags) {
		if state.Containers.IsNull() || !slices.Contains(managed, m) {
			others = append(others, m)
		}
	}

	return others
}

func containerCount(n int) string {
	if n == 1 {
		return "1 connected container"
	}

	return fmt.Sprintf("%d connected containers", n)
}

// checkLockout refuses, before a network is created, a subnet that overlaps
// the network of one of DSM's own interfaces: Docker adds a route for it on
// DSM, which then sends the replies to that network into the bridge. The
// gateway and ip_range lie in the subnet, so the subnet decides. A subnet not
// known yet is checked when it is; one left unset is Docker's own pick, and
// not checked.
func (r *containerNetworkResource) checkLockout(ctx context.Context, plan containerNetworkResourceModel, diags *diag.Diagnostics) {
	if r.data == nil {
		return
	}

	type wanted struct {
		attr   string
		prefix netip.Prefix
	}

	var subnets []wanted

	if p, ok := cidr(plan.Subnet.ValueString(), true); known(plan.Subnet) && ok {
		subnets = append(subnets, wanted{"subnet", p})
	}

	if p, ok := cidr(plan.IPv6Subnet.ValueString(), false); known(plan.IPv6Subnet) && ok && plan.EnableIPv6.ValueBool() {
		subnets = append(subnets, wanted{"ipv6_subnet", p})
	}

	if len(subnets) == 0 {
		return
	}

	interfaces, err := dsmnetwork.Interfaces(ctx, r.data.Client)
	if err != nil {
		kit.AddError(diags, "Reading DSM's network interfaces to check the subnet", err)
		return
	}

	for _, s := range subnets {
		for _, it := range interfaces {
			for _, own := range interfaceNetworks(it) {
				if s.prefix.Overlaps(own) {
					diags.AddAttributeError(tfpath.Root(s.attr), "Subnet overlaps a network of DSM",
						fmt.Sprintf("%s %s overlaps %s, the network of DSM's interface %s. Docker would add a route for it on DSM, which then "+
							"sends its replies to that network into the bridge and cuts access to DSM. Choose a subnet DSM does not use.",
							s.attr, s.prefix, own, it.Name))
				}
			}
		}
	}
}

// interfaceNetworks returns the networks an interface's addresses are in:
// its IPv4 address with its netmask, and its IPv6 addresses with their
// prefix lengths. Unset, unspecified, loopback and link-local addresses are
// left out: they route nothing a bridge could capture.
func interfaceNetworks(it dsmnetwork.Interface) []netip.Prefix {
	var out []netip.Prefix

	add := func(p netip.Prefix) {
		a := p.Addr()
		if a.IsUnspecified() || a.IsLoopback() || a.IsLinkLocalUnicast() {
			return
		}

		out = append(out, p.Masked())
	}

	if it.IPv4 != nil {
		if a, err := netip.ParseAddr(*it.IPv4); err == nil && a.Is4() {
			add(netip.PrefixFrom(a, maskBits(it.Netmask)))
		}
	}

	for _, v := range it.IPv6 {
		if p, err := netip.ParsePrefix(v); err == nil {
			add(p)
		} else if a, err := netip.ParseAddr(v); err == nil {
			add(netip.PrefixFrom(a, a.BitLen()))
		}
	}

	return out
}

// maskBits reads a dotted IPv4 netmask, such as 255.255.255.0, as a prefix
// length; a missing or malformed one counts as 32, the address alone.
func maskBits(mask *string) int {
	if mask == nil {
		return 32
	}

	ip := net.ParseIP(*mask).To4()
	if ip == nil {
		return 32
	}

	// Size answers 0, 0 for a mask whose ones are not all leading.
	ones, size := net.IPMask(ip).Size()
	if size == 0 {
		return 32
	}

	return ones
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

	r.checkLockout(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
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
		want := union(setStrings(ctx, plan.Containers, &resp.Diagnostics), created.Containers)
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

	same := func(v types.String, got string, v4 bool, isAddr bool) bool {
		if !known(v) {
			return true
		}

		if isAddr {
			a, okA := address(v.ValueString(), v4)
			b, okB := address(got, v4)

			return okA && okB && a == b
		}

		a, okA := cidr(v.ValueString(), v4)
		b, okB := cidr(got, v4)

		return okA && okB && a == b
	}

	check := func(name string, ok bool) {
		if !ok {
			fields = append(fields, name)
		}
	}

	check("subnet", same(plan.Subnet, n.Subnet, true, false))
	check("gateway", same(plan.Gateway, n.Gateway, true, true))
	check("ip_range", same(plan.IPRange, n.IPRange, true, false) && (known(plan.IPRange) || n.IPRange == ""))
	check("enable_ipv6", plan.EnableIPv6.ValueBool() == n.IPv6)
	check("ipv6_subnet", same(plan.IPv6Subnet, str(n.IPv6Subnet), false, false))
	check("ipv6_gateway", same(plan.IPv6Gateway, str(n.IPv6Gateway), false, true))
	check("ipv6_ip_range", same(plan.IPv6IPRange, str(n.IPv6IPRange), false, false) && (known(plan.IPv6IPRange) || str(n.IPv6IPRange) == ""))

	return strings.Join(fields, ", ")
}

func str(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

// setMembers makes want the network's member list and waits until DSM lists
// exactly it; current receives the network as last read.
func (r *containerNetworkResource) setMembers(ctx context.Context, c *client.Client, name string, want []string, current *dsmcontainer.Network, diags *diag.Diagnostics) bool {
	return kit.Settle(ctx, diags, kit.Write{
		Summary: "Connecting containers to DSM Docker network",
		Err:     dsmcontainer.SetNetworkContainers(ctx, c, name, want),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			n, found, err := dsmcontainer.FindNetwork(ctx, c, name)
			if err != nil || !found {
				return false, err
			}

			*current = n

			return slices.Equal(n.Containers, want), nil
		},
		NotStored: fmt.Sprintf("Network %q does not list exactly the configured containers.", name),
	})
}

func (r *containerNetworkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state containerNetworkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	if dsmcontainer.BuiltinNetwork(name) {
		resp.Diagnostics.AddError("Docker's own network", fmt.Sprintf("%q is a network Docker makes itself; it cannot be imported or managed.", name))
		return
	}

	n, found, err := dsmcontainer.FindNetwork(ctx, r.data.Client, name)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker network", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if known(state.ID) && n.ID != state.ID.ValueString() {
		resp.Diagnostics.AddError("Docker network was replaced outside Terraform", kit.ReplacedDetail(networkKind, name, "id", n.ID, state.ID.ValueString()))
		return
	}

	// An import has only the name: every setting is taken from DSM.
	if state.ID.IsNull() {
		state.IPRange = orNull(n.IPRange)
		state.EnableIPv6 = types.BoolValue(n.IPv6)
		state.IPv6Subnet = orNull(str(n.IPv6Subnet))
		state.IPv6Gateway = orNull(str(n.IPv6Gateway))
		state.IPv6IPRange = orNull(str(n.IPv6IPRange))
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

	n, ok := r.current(ctx, c, state, "update", &resp.Diagnostics)
	if !ok {
		return
	}

	if !plan.Containers.IsNull() {
		want := setStrings(ctx, plan.Containers, &resp.Diagnostics)
		planned := setStrings(ctx, state.AttachedContainers, &resp.Diagnostics)

		// The list is authoritative, but the plan showed only the members
		// DSM listed then: one connected since is not disconnected.
		var unplanned []string

		for _, m := range n.Containers {
			if !slices.Contains(want, m) && !slices.Contains(planned, m) {
				unplanned = append(unplanned, m)
			}
		}

		if len(unplanned) > 0 {
			r.save(ctx, &resp.State, resp.Identity, state, n, &resp.Diagnostics)
			resp.Diagnostics.AddError("Containers were connected after the plan",
				fmt.Sprintf("Network %q has %s that the plan did not show: %s. The provider disconnects only what a plan showed; run "+
					"terraform apply again to see them in the plan.", name, containerCount(len(unplanned)), strings.Join(unplanned, ", ")))

			return
		}

		if !slices.Equal(n.Containers, want) && !r.setMembers(ctx, c, name, want, &n, &resp.Diagnostics) {
			// Managed now: what DSM lists of the members the plan or the
			// prior state managed; save keeps those DSM lists.
			plan.Containers = stringSet(union(want, setStrings(ctx, state.Containers, &resp.Diagnostics)))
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

	if !known(state.ID) || n.ID != state.ID.ValueString() {
		resp.Diagnostics.AddError("Docker network was replaced outside Terraform", kit.ReplacedDetail(networkKind, name, "id", n.ID, state.ID.ValueString()))
		return
	}

	// Only the containers state lists as managed are disconnected, also
	// for a replacement.
	state.AttachedContainers = stringSet(n.Containers)

	if others := outside(ctx, state, &resp.Diagnostics); len(others) > 0 {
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

// current reads the network before a write and refuses one that is gone or
// replaced.
func (r *containerNetworkResource) current(ctx context.Context, c *client.Client, state containerNetworkResourceModel, op string, diags *diag.Diagnostics) (dsmcontainer.Network, bool) {
	name := state.Name.ValueString()

	n, found, err := dsmcontainer.FindNetwork(ctx, c, name)

	switch {
	case err != nil:
		kit.AddError(diags, "Reading DSM Docker network before "+op, err)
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
	m.AttachedContainers = stringSet(n.Containers)

	if m.IPRange.IsUnknown() || (m.IPRange.IsNull() && n.IPRange != "") || (known(m.IPRange) && !sameCIDR(m.IPRange.ValueString(), n.IPRange)) {
		m.IPRange = orNull(n.IPRange)
	}

	if m.EnableIPv6.IsUnknown() || m.EnableIPv6.ValueBool() != n.IPv6 {
		m.EnableIPv6 = types.BoolValue(n.IPv6)
	}

	keep := func(v types.String, got string, isAddr bool) types.String {
		switch {
		case v.IsUnknown(), v.IsNull() && got != "":
			return orNull(got)
		case known(v) && isAddr && !sameAddr(v.ValueString(), got):
			return orNull(got)
		case known(v) && !isAddr && !sameCIDR(v.ValueString(), got):
			return orNull(got)
		}

		return v
	}

	m.IPv6Subnet = keep(m.IPv6Subnet, str(n.IPv6Subnet), false)
	m.IPv6Gateway = keep(m.IPv6Gateway, str(n.IPv6Gateway), true)
	m.IPv6IPRange = keep(m.IPv6IPRange, str(n.IPv6IPRange), false)

	if !m.Containers.IsNull() && !m.Containers.IsUnknown() {
		var kept []string

		for _, c := range setStrings(ctx, m.Containers, diags) {
			if slices.Contains(n.Containers, c) {
				kept = append(kept, c)
			}
		}

		m.Containers = stringSet(kept)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, containerNetworkIdentityModel{Name: types.StringValue(n.Name)})...)
	}
}

func sameCIDR(a, b string) bool {
	pa, errA := netip.ParsePrefix(a)
	pb, errB := netip.ParsePrefix(b)

	return errA == nil && errB == nil && pa == pb
}

func sameAddr(a, b string) bool {
	pa, errA := netip.ParseAddr(a)
	pb, errB := netip.ParseAddr(b)

	return errA == nil && errB == nil && pa == pb
}
