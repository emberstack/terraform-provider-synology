package snmp

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The SNMPv3 protocols DSM offers. Its API also stores SHA256 and AES256,
// which its UI does not offer; whether the agent then answers was not tried.
var (
	AuthProtocols    = []string{"MD5", "SHA"}
	PrivacyProtocols = []string{"DES", "AES"}
)

// Settings is DSM's SNMP agent. A field DSM did not return is nil. The
// v1/v2c community is never kept: HasCommunity only says whether DSM holds
// one.
type Settings struct {
	Enabled        *bool
	V1V2CEnabled   *bool
	HasCommunity   bool
	V3Enabled      *bool
	V3User         *string
	V3AuthProtocol *string
	V3Privacy      *bool
	V3PrivacyType  *string
	SystemName     *string
	Location       *string
	Contact        *string
}

// Get reads the SNMP settings.
func Get(ctx context.Context, c *client.Client) (Settings, error) {
	var o dsm.Object

	if err := c.Call(ctx, MethodGet, client.Params{}, &o); err != nil {
		return Settings{}, err
	}

	s := Settings{
		Enabled:        o.Bool("enable_snmp"),
		V1V2CEnabled:   o.Bool("enable_snmp_v1v2"),
		V3Enabled:      o.Bool("enable_snmp_v3"),
		V3User:         o.String("rouser"),
		V3AuthProtocol: o.String("auth_type"),
		V3Privacy:      o.Bool("enable_privacy"),
		V3PrivacyType:  o.String("privacy_type"),
		SystemName:     o.String("name"),
		Location:       o.String("location"),
		Contact:        o.String("contact"),
	}

	if community := o.String("rocommunity"); community != nil && *community != "" {
		s.HasCommunity = true
	}

	if s.Enabled == nil || s.V1V2CEnabled == nil || s.V3Enabled == nil {
		return Settings{}, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply lacks enable_snmp, enable_snmp_v1v2 or enable_snmp_v3"}
	}

	return s, nil
}

// On reports whether SNMP is on.
func (s Settings) On() bool { return s.Enabled != nil && *s.Enabled }

// V3On reports whether SNMP and SNMPv3 are on.
func (s Settings) V3On() bool { return s.On() && s.V3Enabled != nil && *s.V3Enabled }

// V1V2COn reports whether SNMP and v1/v2c are on.
func (s Settings) V1V2COn() bool { return s.On() && s.V1V2CEnabled != nil && *s.V1V2CEnabled }

// PrivacyOn reports whether SNMPv3 privacy is on while SNMPv3 is.
func (s Settings) PrivacyOn() bool { return s.V3On() && s.V3Privacy != nil && *s.V3Privacy }
