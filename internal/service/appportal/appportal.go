// Package appportal holds the Login Portal resources and data sources:
// reverse proxy rules, access control profiles, application aliases and the
// portal options.
package appportal

import (
	"context"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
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

// protocolName names p. A number this provider does not know is shown as it
// is, so that it never passes for a protocol the configuration can name.
func protocolName(p int64) string {
	switch p {
	case dsmappportal.ProtocolHTTP:
		return "http"
	case dsmappportal.ProtocolHTTPS:
		return "https"
	}

	return strconv.FormatInt(p, 10)
}

// The HTTP versions as the configuration names them.
var httpVersions = map[string]int64{"1.0": dsmappportal.HTTPVersion10, "1.1": dsmappportal.HTTPVersion11}

// httpVersionName names v, as protocolName does a protocol.
func httpVersionName(v int64) string {
	switch v {
	case dsmappportal.HTTPVersion10:
		return "1.0"
	case dsmappportal.HTTPVersion11:
		return "1.1"
	}

	return strconv.FormatInt(v, 10)
}

// uuidIdentityModel is the identity of a rule or a profile.
type uuidIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

// ruleHost is a host name as a source or destination takes it. DSM refuses one
// with an underscore (4152).
var ruleHost = kit.HostName{MaxLength: 253, Wildcard: true, TrailingDot: true, Brackets: true}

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

// objectsOf reads a list of objects, and reports whether the list and every
// object in it are known. An object that is not reads as the zero T, so the
// others keep their index.
func objectsOf[T any](ctx context.Context, v types.List, diags *diag.Diagnostics) (objects []T, all bool) {
	all = kit.Known(v)

	for _, element := range v.Elements() {
		var one T

		if object, ok := element.(types.Object); ok && kit.Known(object) {
			diags.Append(object.As(ctx, &one, defaultAs)...)
		} else {
			all = false
		}

		objects = append(objects, one)
	}

	return objects, all
}
