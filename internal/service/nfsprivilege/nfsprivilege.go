// Package nfsprivilege holds synology_share_nfs_privileges, the resource and
// the data source: the NFS rules of a shared folder.
package nfsprivilege

import (
	"context"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmnfs "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
)

// The provider's names for DSM's values.
var (
	accessNames = map[string]string{"read_only": "ro", "read_write": "rw"}
	squashNames = map[string]string{
		"none": "root", "root_to_admin": "admin", "root_to_guest": "guest", "all_to_admin": "all_admin", "all_to_guest": "all_guest",
	}
	securityNames = []string{"sys", "krb5", "krb5i", "krb5p"}
)

// ruleModel is one rule as the resource and the data source hold it.
type ruleModel struct {
	Client                  types.String `tfsdk:"client"`
	Access                  types.String `tfsdk:"access"`
	Squash                  types.String `tfsdk:"squash"`
	Async                   types.Bool   `tfsdk:"async"`
	AllowNonprivilegedPorts types.Bool   `tfsdk:"allow_nonprivileged_ports"`
	CrossMount              types.Bool   `tfsdk:"cross_mount"`
	Security                types.Set    `tfsdk:"security"`
}

func providerName(names map[string]string, wire string) string {
	for k, v := range names {
		if v == wire {
			return k
		}
	}

	return wire
}

// toRules turns configured rules into DSM's.
func toRules(ctx context.Context, rules []ruleModel) ([]dsmnfs.Rule, diag.Diagnostics) {
	var diags diag.Diagnostics

	out := make([]dsmnfs.Rule, 0, len(rules))
	for _, r := range rules {
		var security []string
		diags.Append(r.Security.ElementsAs(ctx, &security, false)...)

		squash := r.Squash.ValueString()
		if squash == "" {
			squash = "none"
		}

		out = append(out, dsmnfs.Rule{
			Client:            r.Client.ValueString(),
			Privilege:         accessNames[r.Access.ValueString()],
			RootSquash:        squashNames[squash],
			Async:             r.Async.IsNull() || r.Async.ValueBool(),
			Insecure:          r.AllowNonprivilegedPorts.ValueBool(),
			CrossMount:        r.CrossMount.ValueBool(),
			Sys:               slices.Contains(security, "sys") || r.Security.IsNull(),
			Kerberos:          slices.Contains(security, "krb5"),
			KerberosIntegrity: slices.Contains(security, "krb5i"),
			KerberosPrivacy:   slices.Contains(security, "krb5p"),
		})
	}

	return out, diags
}

// fromRules turns DSM's rules into the provider's.
func fromRules(rules []dsmnfs.Rule) []ruleModel {
	out := make([]ruleModel, 0, len(rules))

	for _, r := range rules {
		var security []attr.Value

		for i, on := range []bool{r.Sys, r.Kerberos, r.KerberosIntegrity, r.KerberosPrivacy} {
			if on {
				security = append(security, types.StringValue(securityNames[i]))
			}
		}

		out = append(out, ruleModel{
			Client:                  types.StringValue(r.Client),
			Access:                  types.StringValue(providerName(accessNames, r.Privilege)),
			Squash:                  types.StringValue(providerName(squashNames, r.RootSquash)),
			Async:                   types.BoolValue(r.Async),
			AllowNonprivilegedPorts: types.BoolValue(r.Insecure),
			CrossMount:              types.BoolValue(r.CrossMount),
			Security:                types.SetValueMust(types.StringType, security),
		})
	}

	return out
}

// hostName is a host name or a wildcard host name, as DSM's dialog accepts
// one: letters, digits, hyphens and dots, with * and ? as wildcards.
var hostName = regexp.MustCompile(`^[A-Za-z0-9*?]([A-Za-z0-9*?.-]*[A-Za-z0-9*?])?$`)

// clientProblem returns why DSM's dialog would refuse client, or "". It
// accepts *, an IPv4 or IPv6 address, an address with a prefix length or an
// IPv4 netmask, a host name and a wildcard host name; it refuses IPv4
// wildcards such as 10.0.0.*.
func clientProblem(client string) string {
	switch {
	case client == "*":
		return ""
	case client == "" || len(client) > 1024:
		return "must be 1 to 1024 characters"
	case strings.ContainsAny(client, " \t`=~!#$%&()_+{}|;'\",<>"):
		return "contains a character DSM does not accept"
	case strings.HasSuffix(client, "/"):
		return "must not end in a slash"
	}

	if addr, mask, ok := strings.Cut(client, "/"); ok {
		a, err := netip.ParseAddr(addr)
		if err != nil {
			return "has a prefix, but is not an IP address before it"
		}

		if _, err := netip.ParsePrefix(client); err == nil {
			return ""
		}

		if m, err := netip.ParseAddr(mask); err == nil && a.Is4() && m.Is4() {
			return ""
		}

		return "has a prefix length or netmask DSM does not accept"
	}

	if _, err := netip.ParseAddr(client); err == nil {
		return ""
	}

	if regexp.MustCompile(`^[0-9.*?]+$`).MatchString(client) {
		return "is an IPv4 wildcard, which DSM refuses; use a prefix such as 10.0.0.0/24"
	}

	if !hostName.MatchString(client) {
		return "is neither an address, a network nor a host name"
	}

	return ""
}

// validateRules checks configured rules as DSM's dialog does, and reports
// each problem on its attribute.
func validateRules(rules []ruleModel) []string {
	var problems []string

	seen := map[string]bool{}

	for i, r := range rules {
		if r.Client.IsUnknown() || r.Client.IsNull() {
			continue
		}

		c := r.Client.ValueString()
		if why := clientProblem(c); why != "" {
			problems = append(problems, fmt.Sprintf("rule %d: client %q %s", i, c, why))
		}

		if seen[strings.ToLower(c)] {
			problems = append(problems, fmt.Sprintf("rule %d: client %q appears twice; DSM keeps one rule per client", i, c))
		}

		seen[strings.ToLower(c)] = true
	}

	return problems
}
