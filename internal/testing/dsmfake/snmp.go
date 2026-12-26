package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"slices"
)

// SNMP (SYNO.Core.SNMP), as DSM 7.4.1 answers it. Its setting group lives in
// the security state, so SecuritySetting reads it; the passwords are kept
// apart and never answered.

const snmpAPI = "SYNO.Core.SNMP"

// codeSNMPInvalid answers a set whose switches do not go together.
const codeSNMPInvalid = 2202

// snmpSetKeys are the keys a set may carry.
var snmpSetKeys = []string{
	"enable_snmp", "enable_snmp_v1v2", "enable_snmp_v3", "rocommunity", "rouser", "auth_type", "password",
	"enable_privacy", "privacy_type", "privacy_key", "name", "location", "contact",
}

// snmpSecrets are the SNMP secrets DSM holds: rocommunity is answered in
// get, as DSM does; the SNMPv3 passwords never are.
type snmpSecrets struct {
	password, privacyKey string
}

func init() {
	register(map[string]API{snmpAPI: {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"}},
		func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
			if key != snmpAPI+"."+method {
				return false
			}

			f.mu.Lock()
			defer f.mu.Unlock()
			f.snmp(w, method, form)

			return true
		})
}

func (f *Fake) snmpSecretState() *snmpSecrets {
	return familyState(f, "snmp", func() *snmpSecrets { return &snmpSecrets{} })
}

// SNMPPassword reports whether DSM holds password as the SNMPv3
// authentication password (privacy false) or privacy password (true).
func (f *Fake) SNMPPassword(privacy bool, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.snmpSecretState()
	if privacy {
		return s.privacyKey == password
	}

	return s.password == password
}

// snmp serves SYNO.Core.SNMP. Callers hold f.mu.
func (f *Fake) snmp(w http.ResponseWriter, method string, form url.Values) {
	group := f.security().groups[snmpAPI]
	secrets := f.snmpSecretState()

	switch method {
	case "get":
		replyOK(w, maps.Clone(group))

		return
	case "set":
	default:
		replyFail(w, 103)
		return
	}

	p, ok := secParams(form)
	if !ok {
		replyFail(w, 101)
		return
	}

	for key := range p {
		if !slices.Contains(snmpSetKeys, key) {
			f.t.Errorf("dsmfake: %s.set carries the unknown key %s", snmpAPI, key)
		}
	}

	enabled, ok := p["enable_snmp"].(bool)
	if !ok {
		replyFail(w, codeSNMPInvalid)
		return
	}

	if !enabled {
		// Off: DSM keeps the descriptive fields. enable_snmp alone, sent while
		// SNMP is already off, forgets the SNMPv3 user, passwords and the
		// community.
		if _, sent := p["enable_snmp_v3"]; !sent && group["enable_snmp"] == false {
			group["rocommunity"] = ""
			group["rouser"] = ""
			secrets.password, secrets.privacyKey = "", ""

			for _, k := range []string{"auth_type", "enable_privacy", "privacy_type"} {
				delete(group, k)
			}
		}

		group["enable_snmp"], group["enable_snmp_v1v2"], group["enable_snmp_v3"] = false, false, false
		replyOK(w, nil)

		return
	}

	v1v2, _ := p["enable_snmp_v1v2"].(bool)
	v3, _ := p["enable_snmp_v3"].(bool)

	str := func(key string) string {
		if v, ok := p[key].(string); ok {
			return v
		}

		v, _ := group[key].(string)

		return v
	}

	community, user, password := str("rocommunity"), str("rouser"), secrets.password
	if v, ok := p["password"].(string); ok {
		password = v
	}

	privacyKey := secrets.privacyKey
	if v, ok := p["privacy_key"].(string); ok {
		privacyKey = v
	}

	privacy, _ := group["enable_privacy"].(bool)
	if v, ok := p["enable_privacy"].(bool); ok {
		privacy = v
	}

	switch {
	case !v1v2 && !v3,
		v1v2 && community == "",
		v3 && (user == "" || len(password) < 8),
		v3 && privacy && (len(privacyKey) < 8 || str("privacy_type") == ""):
		replyFail(w, codeSNMPInvalid)
		return
	}

	for _, k := range []string{"rocommunity", "rouser", "auth_type", "privacy_type", "name", "location", "contact"} {
		if v, ok := p[k].(string); ok {
			group[k] = v
		}
	}

	if v3 {
		if _, ok := group["auth_type"]; !ok {
			group["auth_type"] = "MD5"
		}

		group["enable_privacy"] = privacy
	}

	secrets.password, secrets.privacyKey = password, privacyKey
	group["enable_snmp"], group["enable_snmp_v1v2"], group["enable_snmp_v3"] = true, v1v2, v3

	replyOK(w, nil)
}
