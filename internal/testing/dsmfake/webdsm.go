package dsmfake

import (
	"maps"
	"net/http"
	"net/url"
	"strings"
)

// DSM's own web service (SYNO.Core.Web.DSM, read only here) and its external
// access address (SYNO.Core.Web.DSM.External). DSM serves itself on HTTP
// 5000 and HTTPS 5001, without a custom domain; the external address starts
// empty, and get leaves out a port that is not set.

type webDSMState struct {
	web      map[string]any
	external map[string]any
}

func init() {
	register(map[string]API{
		"SYNO.Core.Web.DSM":          {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.Web.DSM.External": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		api := strings.TrimSuffix(key, "."+method)
		if api != "SYNO.Core.Web.DSM" && api != "SYNO.Core.Web.DSM.External" {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		s := f.webDSM()

		switch {
		case api == "SYNO.Core.Web.DSM" && method == "get":
			replyOK(w, maps.Clone(s.web))
		case api == "SYNO.Core.Web.DSM.External" && method == "get":
			replyOK(w, maps.Clone(s.external))
		case api == "SYNO.Core.Web.DSM.External" && method == "set":
			host, ok := jsonValue[string](form, "hostname")
			if !ok {
				replyFail(w, 101)
				return true
			}

			next := map[string]any{"hostname": host}

			for _, key := range []string{"http_port", "https_port"} {
				if port, ok := jsonValue[float64](form, key); ok && form.Get(key) != "null" {
					next[key] = int(port)
				}
			}

			if next["http_port"] != nil && next["http_port"] == next["https_port"] {
				replyFail(w, 101)
				return true
			}

			s.external = next
			replyOK(w, nil)
		default:
			replyFail(w, 103)
		}

		return true
	})
}

// webDSM returns the web service state. Callers hold f.mu.
func (f *Fake) webDSM() *webDSMState {
	return familyState(f, "webdsm", func() *webDSMState {
		return &webDSMState{
			web: map[string]any{
				"enable_custom_domain": false, "enable_hsts": false, "enable_https_redirect": false,
				"fqdn": nil, "http_port": 5000, "https_port": 5001, "main_app": "DSM",
			},
			external: map[string]any{"hostname": ""},
		}
	})
}

// SetDSMWeb sets DSM's own ports and custom domain ("" for none).
func (f *Fake) SetDSMWeb(httpPort, httpsPort int, fqdn string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := f.webDSM()
	s.web["http_port"], s.web["https_port"], s.web["fqdn"] = httpPort, httpsPort, nil

	if fqdn != "" {
		s.web["fqdn"] = fqdn
	}
}

// ExternalAccess returns the external access address as get answers it.
func (f *Fake) ExternalAccess() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return maps.Clone(f.webDSM().external)
}

// SetExternalAccess replaces the external access address, as a change made
// in DSM; a port of 0 is not set.
func (f *Fake) SetExternalAccess(hostname string, httpPort, httpsPort int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	e := map[string]any{"hostname": hostname}
	if httpPort != 0 {
		e["http_port"] = httpPort
	}

	if httpsPort != 0 {
		e["https_port"] = httpsPort
	}

	f.webDSM().external = e
}
