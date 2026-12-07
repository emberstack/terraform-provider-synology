package dsmfake

import (
	"net/http"
	"net/url"
)

// The automatic configuration backup (SYNO.Backup.Config.AutoBackup), off,
// as on a DSM without a Synology account. get v2 answers 103, as DSM does.
// The fake leaves out the account and password DSM also returns.

// defaultConfigBackup is what SYNO.Backup.Config.AutoBackup get answers; SetConfigBackup changes it.
var defaultConfigBackup = map[string]any{"enable": false, "enc_method": "manual", "last_status": "none"}

func init() {
	register(map[string]API{
		"SYNO.Backup.Config.AutoBackup": {Path: "entry.cgi", MinVersion: 1, MaxVersion: 2, RequestFormat: "JSON"},
	}, func(f *Fake, w http.ResponseWriter, key, method string, form url.Values) bool {
		if key != "SYNO.Backup.Config.AutoBackup."+method {
			return false
		}

		if method != "get" || form.Get("version") != "1" {
			replyFail(w, 103)
			return true
		}

		f.mu.Lock()
		defer f.mu.Unlock()

		replyOK(w, cloneJSON(*f.configBackup()))

		return true
	})
}

func (f *Fake) configBackup() *map[string]any {
	return familyState(f, "configbackup", func() *map[string]any {
		m := cloneJSON(defaultConfigBackup)
		return &m
	})
}

// SetConfigBackup replaces what the configuration backup's get answers, as
// DSM would after backups ran.
func (f *Fake) SetConfigBackup(status map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()

	*f.configBackup() = cloneJSON(status)
}
