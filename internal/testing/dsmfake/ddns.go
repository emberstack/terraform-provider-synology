package dsmfake

import (
	"net/http"
	"net/url"
)

// The read side of DDNS (SYNO.Core.DDNS.ExtIP, SYNO.Core.DDNS.Ethernet): one
// WAN address and one interface, in documentation ranges. DSM reports a
// missing external IPv6 address as "0:0:0:0:0:0:0:0".

func init() {
	register(map[string]API{
		"SYNO.Core.DDNS.ExtIP":    {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
		"SYNO.Core.DDNS.Ethernet": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(_ *Fake, w http.ResponseWriter, key, _ string, _ url.Values) bool {
		switch key {
		case "SYNO.Core.DDNS.ExtIP.list":
			replyOK(w, []map[string]any{{"type": "WAN", "ip": "192.0.2.10", "ipv6": "0:0:0:0:0:0:0:0"}})
		case "SYNO.Core.DDNS.Ethernet.list":
			replyOK(w, []map[string]any{{"ifname": "eth0", "ip": "198.51.100.7", "ipv6": []string{}}})
		default:
			return false
		}

		return true
	})
}
