package dsmfake

import (
	"encoding/json"
	"net/http"
	"net/url"
)

// NFS rules of shared folders: SYNO.Core.FileServ.NFS.SharePrivilege. load
// answers the rules in order; save replaces them.

// codeNFSNoShare answers load and save for a shared folder DSM does not have.
const codeNFSNoShare = 2370

func init() {
	register(map[string]API{
		"SYNO.Core.FileServ.NFS.SharePrivilege": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if key != "SYNO.Core.FileServ.NFS.SharePrivilege.load" && key != "SYNO.Core.FileServ.NFS.SharePrivilege.save" {
			return false
		}

		f.mu.Lock()
		defer f.mu.Unlock()
		f.nfsPrivilege(w, method, form)

		return true
	})
}

type nfsState struct {
	rules map[string][]map[string]any
	saves int
	// after counts the loads before pending replaces a shared folder's
	// rules, as a change made in DSM between two reads.
	after   int
	pending map[string][]map[string]any
}

func newNFSState() *nfsState {
	return &nfsState{rules: map[string][]map[string]any{}}
}

// nfsRuleKeys are the keys of a rule as DSM answers and takes it.
var nfsRuleKeys = []string{"client", "privilege", "root_squash", "async", "insecure", "crossmnt", "security_flavor"}

func (f *Fake) nfsPrivilege(w http.ResponseWriter, method string, form url.Values) {
	key := "SYNO.Core.FileServ.NFS.SharePrivilege." + method
	share := f.jsonString(key, "share_name", form)

	if f.shareNamed(share) == nil {
		replyFail(w, codeNFSNoShare)
		return
	}

	s := familyState(f, "nfs", newNFSState)

	switch method {
	case "load":
		if s.pending != nil {
			if s.after == 0 {
				for k, v := range s.pending {
					s.rules[k] = v
				}

				s.pending = nil
			} else {
				s.after--
			}
		}

		rules := s.rules[share]
		if rules == nil {
			rules = []map[string]any{}
		}

		replyOK(w, map[string]any{"rule": rules})
	case "save":
		var rules []map[string]any
		if err := json.Unmarshal([]byte(form.Get("rule")), &rules); err != nil {
			f.t.Errorf("dsmfake: %s rule is not a JSON array of objects", key)
			replyFail(w, 101)

			return
		}

		// DSM takes the list as it is, the same client twice included, and
		// whether the NFS service runs or not.
		for _, r := range rules {
			for _, k := range nfsRuleKeys {
				if _, ok := r[k]; !ok {
					f.t.Errorf("dsmfake: %s rule lacks %s", key, k)
				}
			}
		}

		s.rules[share] = rules
		s.saves++
		replyOK(w, nil)
	}
}

// SetNFSRules replaces a shared folder's NFS rules, as a change made in DSM.
// Each rule is DSM's object: client, privilege, root_squash, async, insecure,
// crossmnt and security_flavor.
func (f *Fake) SetNFSRules(share string, rules []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	familyState(f, "nfs", newNFSState).rules[share] = rules
}

// SetNFSRulesAfterLoads replaces a shared folder's NFS rules once that many
// more loads have been answered, as a change made in DSM between a refresh
// and an apply.
func (f *Fake) SetNFSRulesAfterLoads(loads int, share string, rules []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	s := familyState(f, "nfs", newNFSState)
	s.after, s.pending = loads, map[string][]map[string]any{share: rules}
}

// NFSRules returns a shared folder's NFS rules as DSM holds them.
func (f *Fake) NFSRules(share string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]map[string]any(nil), familyState(f, "nfs", newNFSState).rules[share]...)
}

// NFSSaves counts the saves of NFS rules.
func (f *Fake) NFSSaves() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return familyState(f, "nfs", newNFSState).saves
}
