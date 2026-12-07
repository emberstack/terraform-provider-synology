// Package appportal holds the Login Portal resources and data sources:
// reverse proxy rules, access control profiles, application aliases and the
// portal options.
package appportal

import (
	"context"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	dsmwebdsm "github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
)

// readBackBudget bounds how long a read-back waits for DSM to show a Login
// Portal write.
const readBackBudget = 30 * time.Second

const (
	ruleKind    = "reverse proxy rule"
	profileKind = "access control profile"
)

// defaultAs reads an object as a struct.
var defaultAs = basetypes.ObjectAsOptions{}

var (
	endpointTypes = map[string]attr.Type{"protocol": types.StringType, "hostname": types.StringType, "port": types.Int64Type}
	headerTypes   = map[string]attr.Type{"name": types.StringType, "value": types.StringType}
	accessTypes   = map[string]attr.Type{"address": types.StringType, "allow": types.BoolType}
)

// The protocols as the configuration names them.
var protocols = map[string]int64{"http": dsmappportal.ProtocolHTTP, "https": dsmappportal.ProtocolHTTPS}

func protocolName(p int64) string {
	if p == dsmappportal.ProtocolHTTPS {
		return "https"
	}

	return "http"
}

// The HTTP versions as the configuration names them.
var httpVersions = map[string]int64{"1.0": dsmappportal.HTTPVersion10, "1.1": dsmappportal.HTTPVersion11}

func httpVersionName(v int64) string {
	if v == dsmappportal.HTTPVersion10 {
		return "1.0"
	}

	return "1.1"
}

// hostPattern is a host name or address in lower case, as a source or
// destination takes it. DSM compares sources case-sensitively while nginx
// does not, so upper case is refused.
var hostPattern = regexp.MustCompile(`^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// checkHost returns why host is not a lower-case host name or IP address, or
// "".
func checkHost(host string) string {
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return ""
	}

	switch {
	case len(host) > 253:
		return "is longer than 253 characters"
	case strings.ToLower(host) != host:
		return "must be in lower case: DSM tells sources apart case-sensitively, but browsers and nginx do not"
	case !hostPattern.MatchString(host):
		return "is not a host name or IP address"
	}

	return ""
}

// checkAddress returns why a profile address is not an IP address or CIDR
// prefix, or "".
func checkAddress(a string) string {
	if strings.Contains(a, "/") {
		if _, err := netip.ParsePrefix(a); err != nil {
			return "is not a CIDR prefix"
		}

		return ""
	}

	if _, err := netip.ParseAddr(a); err != nil {
		return "is not an IP address"
	}

	return ""
}

// loopback reports the hosts the Login Portal treats as DSM itself.
func loopback(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "0.0.0.0", "::1", "0:0:0:0:0:0:0:1":
		return true
	}

	return false
}

// dsmPortProblem returns why a rule listening on host:port would take
// requests meant for DSM's own web interface or Web API, or "".
func dsmPortProblem(web dsmwebdsm.Web, host *string, port int64) string {
	switch {
	case port == web.HTTPPort || port == web.HTTPSPort:
		return fmt.Sprintf("Port %d is one DSM serves its own web interface and Web API on (HTTP %d, HTTPS %d). A rule there could take "+
			"the requests the provider and DSM's users send to DSM, so the provider refuses it.", port, web.HTTPPort, web.HTTPSPort)
	case web.FQDN != nil && host != nil && strings.EqualFold(*web.FQDN, *host) && (port == 80 || port == 443):
		return fmt.Sprintf("DSM serves itself on the domain %s on ports 80 and 443. A rule with that source would take its requests, "+
			"so the provider refuses it.", *host)
	}

	return ""
}

// endpointProblem returns why a rule listening on host:port would take the
// requests the provider sends to DSM through its endpoint, or "": a source on
// the endpoint's port for the endpoint's host, compared without case, or for
// every host. A port the endpoint leaves out is 80 for http and 443 for https.
func endpointProblem(endpoint string, host *string, port int64) string {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return ""
	}

	p := u.Port()
	if p == "" {
		switch strings.ToLower(u.Scheme) {
		case "http":
			p = "80"
		case "https":
			p = "443"
		}
	}

	if n, err := strconv.ParseInt(p, 10, 64); err != nil || n != port {
		return ""
	}

	if host != nil && !sameHostName(*host, u.Hostname()) {
		return ""
	}

	return fmt.Sprintf("The provider's endpoint is this host on port %d. A rule there could take the requests the provider sends to "+
		"DSM, so the provider refuses it.", port)
}

// sameHostName compares host names without case, and IP addresses by value,
// so two spellings of one IPv6 address match.
func sameHostName(a, b string) bool {
	a, b = strings.Trim(a, "[]"), strings.Trim(b, "[]")

	if x, err := netip.ParseAddr(a); err == nil {
		y, err := netip.ParseAddr(b)
		return err == nil && x.Unmap() == y.Unmap()
	}

	return strings.EqualFold(strings.TrimSuffix(a, "."), strings.TrimSuffix(b, "."))
}

func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
}

// readWeb reads where DSM serves itself, for the plan-time lockout check.
func readWeb(ctx context.Context, c *client.Client) (dsmwebdsm.Web, error) {
	return dsmwebdsm.GetWeb(ctx, c)
}

// oneOf is a string validator: the value must be one of values.
type oneOf []string

func (v oneOf) Description(context.Context) string {
	return "must be one of " + strings.Join(v, ", ")
}

func (v oneOf) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v oneOf) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}

	for _, allowed := range v {
		if req.ConfigValue.ValueString() == allowed {
			return
		}
	}

	resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", fmt.Sprintf("%s %s.", req.Path, v.Description(context.Background())))
}

// between is an integer validator: the value must lie in [min, max].
type between [2]int64

func (v between) Description(context.Context) string {
	return fmt.Sprintf("must be between %d and %d", v[0], v[1])
}

func (v between) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v between) ValidateInt64(_ context.Context, req validator.Int64Request, resp *validator.Int64Response) {
	if !known(req.ConfigValue) {
		return
	}

	if n := req.ConfigValue.ValueInt64(); n < v[0] || n > v[1] {
		resp.Diagnostics.AddAttributeError(req.Path, "Value out of range", fmt.Sprintf("%s %s; got %d.", req.Path, v.Description(context.Background()), n))
	}
}

// lengthBetween is a string validator: the value must have between min and
// max characters.
type lengthBetween [2]int

func (v lengthBetween) Description(context.Context) string {
	return fmt.Sprintf("must have between %d and %d characters", v[0], v[1])
}

func (v lengthBetween) MarkdownDescription(ctx context.Context) string { return v.Description(ctx) }

func (v lengthBetween) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !known(req.ConfigValue) {
		return
	}

	if n := utf8.RuneCountInString(req.ConfigValue.ValueString()); n < v[0] || n > v[1] {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid length", fmt.Sprintf("%s %s; got %d.", req.Path, v.Description(context.Background()), n))
	}
}
