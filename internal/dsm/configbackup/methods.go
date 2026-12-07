// Package configbackup is the automatic configuration backup to a Synology
// account, SYNO.Backup.Config.AutoBackup, read only.
package configbackup

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const api = "SYNO.Backup.Config.AutoBackup"

// MethodGet reads the backup's state. DSM advertises versions 1 and 2, but
// get v2 answers 103, so the provider uses 1. The reply also carries pwd and
// myds_account, which the provider never models. The API's writes are out of
// scope: set returns recovery-key material.
var MethodGet = client.Method{API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}

// Methods lists every method the family calls.
var Methods = []client.Method{MethodGet}
