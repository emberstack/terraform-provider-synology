// Package nfsprivilege is SYNO.Core.FileServ.NFS.SharePrivilege: the NFS
// rules of a shared folder, which hosts may mount it and how.
package nfsprivilege

import "github.com/emberstack/terraform-provider-synology/internal/client"

const api = "SYNO.Core.FileServ.NFS.SharePrivilege"

// Codes DSM answers on SYNO.Core.FileServ.NFS.SharePrivilege.
const (
	// CodeNoShare answers load and save for a shared folder DSM does not
	// have.
	CodeNoShare = 2370
	// CodeMountPoint and CodeHFSMountPoint answer a save on a shared folder
	// that is a mount point, where NFS is not supported.
	CodeMountPoint    = 2371
	CodeHFSMountPoint = 2372
	// CodeKerberosKey answers a save of a Kerberos rule while the Kerberos
	// key DSM holds is not usable.
	CodeKerberosKey = 2331
	// CodeRefused answers a save DSM will not accept.
	CodeRefused = 3300
)

var codes = map[int]string{
	CodeNoShare:       "no such shared folder",
	CodeMountPoint:    "NFS is not supported on a shared folder that is a mount point",
	CodeHFSMountPoint: "NFS is not supported on an HFS+ mount point",
	CodeKerberosKey:   "the NFS Kerberos key is not valid",
	CodeRefused:       "DSM refused the NFS rules",
}

// The methods. load takes share_name and answers {rule: [...]}, each rule
// {client, privilege (ro, rw), root_squash (root, admin, guest, all_admin,
// all_guest), async, insecure, crossmnt, security_flavor {sys, kerberos,
// kerberos_integrity, kerberos_privacy}}, in the order DSM evaluates them.
// save takes share_name and the whole ordered rule list, replaces what DSM
// had, and answers no data. DSM takes and keeps rules whether the NFS
// service runs or not, and does not refuse the same client twice.
var (
	MethodLoad = client.Method{API: api, Name: "load", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodSave = client.Method{API: api, Name: "save", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "share_name", Is: client.IsName}}}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodLoad, MethodSave}
