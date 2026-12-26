package container

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
)

func TestIPFamily(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		value          string
		prefix4, addr4 bool
		prefix6, addr6 bool
	}{
		{value: "198.51.100.0/24", prefix4: true},
		{value: "198.51.100.1/24", prefix4: true},
		{value: "198.51.100.1", addr4: true},
		{value: "2001:db8:1::/64", prefix6: true},
		{value: "2001:db8:1::1/64", prefix6: true},
		{value: "2001:db8:1::1", addr6: true},
		{value: "fe80::1%eth0"},
		{value: "::ffff:198.51.100.0/120"},
		{value: "x"},
	} {
		_, p4 := ipv4.parsePrefix(tc.value)
		_, a4 := ipv4.parseAddr(tc.value)
		_, p6 := ipv6.parsePrefix(tc.value)
		_, a6 := ipv6.parseAddr(tc.value)

		if p4 != tc.prefix4 || a4 != tc.addr4 || p6 != tc.prefix6 || a6 != tc.addr6 {
			t.Errorf("%s: IPv4 prefix %v, address %v; IPv6 prefix %v, address %v", tc.value, p4, a4, p6, a6)
		}
	}
}

// What DSM lists is compared by value: an address it writes in another form is
// the same one, and a range it lists where none is configured is not.
func TestNetworkDiffers(t *testing.T) {
	t.Parallel()

	ptr := func(s string) *string { return &s }

	plan := containerNetworkResourceModel{
		Subnet: types.StringValue("198.51.100.0/24"), Gateway: types.StringValue("198.51.100.1"), IPRange: types.StringNull(),
		EnableIPv6: types.BoolValue(true), IPv6Subnet: types.StringValue("2001:DB8:1::/64"), IPv6Gateway: types.StringValue("2001:db8:1:0::1"),
		IPv6IPRange: types.StringNull(),
	}

	listed := dsmcontainer.Network{
		Subnet: "198.51.100.0/24", Gateway: "198.51.100.1", IPv6: true, IPv6Subnet: ptr("2001:db8:1::/64"), IPv6Gateway: ptr("2001:db8:1::1"),
	}

	for _, tc := range []struct {
		change func(*dsmcontainer.Network)
		want   string
	}{
		{func(*dsmcontainer.Network) {}, ""},
		{func(n *dsmcontainer.Network) { n.Subnet = "203.0.113.0/24" }, "subnet"},
		{func(n *dsmcontainer.Network) { n.Gateway = "198.51.100.2" }, "gateway"},
		{func(n *dsmcontainer.Network) { n.IPRange = "198.51.100.128/25" }, "ip_range"},
		{func(n *dsmcontainer.Network) { n.IPv6 = false }, "enable_ipv6"},
		{func(n *dsmcontainer.Network) { n.IPv6Subnet, n.IPv6Gateway = nil, nil }, "ipv6_subnet, ipv6_gateway"},
	} {
		n := listed
		tc.change(&n)

		if got := networkDiffers(plan, n); got != tc.want {
			t.Errorf("networkDiffers(%+v) = %q, want %q", n, got, tc.want)
		}
	}
}

func TestRegistryURLProblem(t *testing.T) {
	t.Parallel()

	for u, ok := range map[string]bool{
		"https://registry.example.com":          true,
		"http://registry.example.com:5000/v2":   true,
		"https://tfacc:x@registry.example.com":  false,
		"registry.example.com":                  false,
		"ftp://registry.example.com":            false,
		"https://":                              false,
		"https://registry.example.com/":         true,
		"https://registry.example.com?":         true,
		"https://registry.example.com#fragment": true,
		"https://registry.example.com/%zz":      false,
	} {
		if why := registryURLProblem(u); (why == "") != ok {
			t.Errorf("registryURLProblem(%q) = %q", u, why)
		}
	}
}

// Deletion protection counts as on while state has no value for it.
func TestImageProtected(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		value types.Bool
		want  bool
	}{
		{types.BoolNull(), true}, {types.BoolValue(true), true}, {types.BoolValue(false), false},
	} {
		if got := imageProtected(containerImageResourceModel{DeletionProtection: tc.value}); got != tc.want {
			t.Errorf("imageProtected(%v) = %v, want %v", tc.value, got, tc.want)
		}
	}
}
