// Package nfsprivilege holds synology_share_nfs_privileges, the resource and
// the data source: the NFS rules of a shared folder.
package nfsprivilege

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmnfsprivilege "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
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

// toRules turns the rules of a plan or a state into DSM's. The schema's
// defaults have filled in what the configuration left out.
func toRules(ctx context.Context, rules []ruleModel) ([]dsmnfsprivilege.Rule, diag.Diagnostics) {
	var diags diag.Diagnostics

	out := make([]dsmnfsprivilege.Rule, 0, len(rules))
	for _, r := range rules {
		var security []string
		diags.Append(r.Security.ElementsAs(ctx, &security, false)...)

		out = append(out, dsmnfsprivilege.Rule{
			Client:            r.Client.ValueString(),
			Privilege:         accessNames[r.Access.ValueString()],
			RootSquash:        squashNames[r.Squash.ValueString()],
			Async:             r.Async.ValueBool(),
			Insecure:          r.AllowNonprivilegedPorts.ValueBool(),
			CrossMount:        r.CrossMount.ValueBool(),
			Sys:               slices.Contains(security, "sys"),
			Kerberos:          slices.Contains(security, "krb5"),
			KerberosIntegrity: slices.Contains(security, "krb5i"),
			KerberosPrivacy:   slices.Contains(security, "krb5p"),
		})
	}

	return out, diags
}

// fromRules turns DSM's rules into the provider's.
func fromRules(rules []dsmnfsprivilege.Rule) []ruleModel {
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

// maxClient is the longest client DSM keeps in a rule with every option on. It
// acknowledges a longer one and stores no rule at all; how long depends on the
// rule's other settings (428 with the fewest tried).
const maxClient = 393

// refusedInClient are the characters DSM refuses in a client (2301).
const refusedInClient = `=|'"()`

// clientProblem returns why client can never admit a client, or "". DSM refuses
// one with a space or a character of refusedInClient (2301), makes two rules of
// one with a tab, and stores nearly anything else as sent: names, wildcards,
// netgroups such as @hosts, and addresses it does not check.
func clientProblem(client string) string {
	switch {
	case client == "" || len(client) > maxClient:
		return fmt.Sprintf("must be 1 to %d bytes", maxClient)
	case strings.IndexFunc(client, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0:
		return "contains a space, which DSM does not accept"
	case strings.ContainsAny(client, refusedInClient):
		return "contains one of " + refusedInClient + ", which DSM does not accept"
	case strings.HasSuffix(client, "/"):
		return "must not end in a slash"
	}

	addr, mask, ok := strings.Cut(client, "/")
	if !ok {
		return ""
	}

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

	return "has a prefix length or netmask that is not one"
}
