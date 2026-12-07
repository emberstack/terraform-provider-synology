package nfsprivilege

import (
	"context"
	"encoding/json"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Rule is one NFS rule as DSM holds it, in DSM's own values.
type Rule struct {
	// Client is the host, network or wildcard the rule admits, such as
	// 192.0.2.0/24 or *.example.com.
	Client string
	// Privilege is ro or rw.
	Privilege string
	// RootSquash is root (no mapping), admin, guest, all_admin or all_guest.
	RootSquash string
	Async      bool
	// Insecure admits requests from ports above 1023.
	Insecure bool
	// CrossMount lets clients reach mounts below the shared folder, such as
	// its snapshots.
	CrossMount bool
	// The security flavours: AUTH_SYS and the three Kerberos ones.
	Sys               bool
	Kerberos          bool
	KerberosIntegrity bool
	KerberosPrivacy   bool
}

// Load returns a shared folder's NFS rules in DSM's order. DSM answers a
// shared folder it does not have with CodeNoShare. Every rule must carry
// every field: rules are written back whole, so none is built from a guess.
func Load(ctx context.Context, c *client.Client, share string) ([]Rule, error) {
	var data map[string]json.RawMessage
	if err := c.Call(ctx, MethodLoad, client.Params{"share_name": share}, &data); err != nil {
		return nil, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodLoad.API, Method: MethodLoad.Name, What: what}
	}

	raw, ok := data["rule"]
	if !ok {
		return nil, unexpected("the reply has no rule list")
	}

	items, err := dsm.DecodeArray(MethodLoad, raw)
	if err != nil {
		return nil, err
	}

	rules := make([]Rule, 0, len(items))
	for _, item := range items {
		var flavor dsm.Object
		if raw, ok := item["security_flavor"]; ok {
			_ = json.Unmarshal(raw, &flavor)
		}

		strs := []*string{item.String("client"), item.String("privilege"), item.String("root_squash")}
		bools := []*bool{item.Bool("async"), item.Bool("insecure"), item.Bool("crossmnt"),
			flavor.Bool("sys"), flavor.Bool("kerberos"), flavor.Bool("kerberos_integrity"), flavor.Bool("kerberos_privacy")}

		for _, s := range strs {
			if s == nil {
				return nil, unexpected("an NFS rule lacks its client, privilege or squash")
			}
		}

		for _, b := range bools {
			if b == nil {
				return nil, unexpected("an NFS rule lacks a flag or security flavour")
			}
		}

		rules = append(rules, Rule{
			Client: *strs[0], Privilege: *strs[1], RootSquash: *strs[2],
			Async: *bools[0], Insecure: *bools[1], CrossMount: *bools[2],
			Sys: *bools[3], Kerberos: *bools[4], KerberosIntegrity: *bools[5], KerberosPrivacy: *bools[6],
		})
	}

	return rules, nil
}

// Save replaces a shared folder's NFS rules with rules, in this order.
func Save(ctx context.Context, c *client.Client, share string, rules []Rule) error {
	defer dsm.Serialize(c, api+"/"+share)()

	wire := make([]map[string]any, 0, len(rules))
	for _, r := range rules {
		wire = append(wire, map[string]any{
			"client":      r.Client,
			"privilege":   r.Privilege,
			"root_squash": r.RootSquash,
			"async":       r.Async,
			"insecure":    r.Insecure,
			"crossmnt":    r.CrossMount,
			"security_flavor": map[string]bool{
				"sys":                r.Sys,
				"kerberos":           r.Kerberos,
				"kerberos_integrity": r.KerberosIntegrity,
				"kerberos_privacy":   r.KerberosPrivacy,
			},
		})
	}

	return c.Call(ctx, MethodSave, client.Params{"share_name": share, "rule": wire}, nil)
}

// Equal reports whether two rule lists are the same, in the same order.
func Equal(a, b []Rule) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}
