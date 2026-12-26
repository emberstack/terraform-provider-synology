// Package fileservice is Control Panel > File Services: the setting groups of
// the SMB, NFS, AFP, FTP, SFTP, rsync and TFTP services, WS-Discovery, file
// transfer logging, Time Machine, reflink copy, the FTP security and chroot
// rules (SYNO.Core.FileServ.*, SYNO.Backup.Service.NetworkBackup,
// SYNO.Core.SyslogClient.FileTransfer, SYNO.Core.TFTP), and rsync accounts
// (SYNO.Core.FileServ.Rsync.Account).
package fileservice

import "github.com/emberstack/terraform-provider-synology/internal/client"

// The APIs.
const (
	APISMB              = "SYNO.Core.FileServ.SMB"
	APINFS              = "SYNO.Core.FileServ.NFS"
	APINFSAdvanced      = "SYNO.Core.FileServ.NFS.AdvancedSetting"
	APIAFP              = "SYNO.Core.FileServ.AFP"
	APIFTP              = "SYNO.Core.FileServ.FTP"
	APISFTP             = "SYNO.Core.FileServ.FTP.SFTP"
	APIFTPSecurity      = "SYNO.Core.FileServ.FTP.Security"
	APIFTPChroot        = "SYNO.Core.FileServ.FTP.ChrootUser"
	APIRsync            = "SYNO.Backup.Service.NetworkBackup"
	APIRsyncAccount     = "SYNO.Core.FileServ.Rsync.Account"
	APIWSDiscovery      = "SYNO.Core.FileServ.ServiceDiscovery.WSTransfer"
	APIServiceDiscovery = "SYNO.Core.FileServ.ServiceDiscovery"
	APITransferLog      = "SYNO.Core.SyslogClient.FileTransfer"
	APITFTP             = "SYNO.Core.TFTP"
	APIReflinkCopy      = "SYNO.Core.FileServ.ReflinkCopy"
	APIMSDFS            = "SYNO.Core.FileServ.SMB.MSDFS"
)

// Codes DSM answers on the file-service APIs.
const (
	// CodeFTPBadRequest answers an FTP or SFTP set without the service's
	// enable flags (enable_ftp and enable_ftps, or enable), and an FTP set
	// with an empty ext_ip.
	CodeFTPBadRequest = 1901
	// CodeFTPBadTimeout answers an FTP set whose timeout is not 1 to 7200.
	CodeFTPBadTimeout = 1902
	// CodeFTPPort answers an FTP set whose port is invalid or in use.
	CodeFTPPort = 1903
	// CodeFTPPassivePorts answers an FTP set whose passive port range is
	// invalid or in use.
	CodeFTPPassivePorts = 1904
	// CodeFTPAnonymousShare answers an FTP security set whose anonymous root
	// shared folder is not one anonymous FTP may use.
	CodeFTPAnonymousShare = 1905
	// CodeSFTPPort answers an SFTP set whose port is invalid or in use.
	CodeSFTPPort = 1951
	// CodeSMBBadRequest answers an SMB set without enable_samba, or with a
	// workgroup or WINS server DSM does not take.
	CodeSMBBadRequest = 2001
	// CodeSMBProtocols answers an SMB set of the lowest protocol without the
	// highest, and a DFS link name DSM does not take.
	CodeSMBProtocols = 2002
	// CodeAFPBadRequest answers an AFP set without enable_afp.
	CodeAFPBadRequest = 2101
	// CodeNFSBadRequest answers an NFS set without enable_nfs, and an NFS
	// advanced set without the whole dialog or with custom_port_enable as a
	// number.
	CodeNFSBadRequest = 2301
	// CodeTFTPNoRoot answers a TFTP set that turns TFTP on while it has no
	// root folder.
	CodeTFTPNoRoot = 6006
	// CodeTFTPClientRange answers a TFTP set whose client range is not IPv4
	// addresses.
	CodeTFTPClientRange = 6012
	// CodeTFTPRootPath answers a TFTP set whose root_path is empty, starts
	// with a slash, or names a folder that does not exist.
	CodeTFTPRootPath = 6013
	// CodeRsyncNoUser answers an rsync account create, set or delete for a
	// name that is no DSM user, or, for set and delete, has no account.
	CodeRsyncNoUser = 6705
	// CodeRsyncAccountExists answers an rsync account create for a user who
	// has one.
	CodeRsyncAccountExists = 6706
	// CodeTransferLogProtocol answers get_level and set_level for a protocol
	// other than cifs.
	CodeTransferLogProtocol = 5001
	// CodeTimeMachineNoShare answers a Time Machine set that names a shared
	// folder DSM does not have.
	CodeTimeMachineNoShare = 402
)

var (
	smbCodes = map[int]string{
		CodeSMBBadRequest: "the request is missing a parameter DSM needs, such as enable_samba, or has a workgroup or WINS server DSM does not take",
		CodeSMBProtocols:  "the lowest protocol is sent without the highest",
	}
	nfsCodes  = map[int]string{CodeNFSBadRequest: "the request is missing a parameter DSM needs, such as enable_nfs"}
	advCodes  = map[int]string{CodeNFSBadRequest: "DSM wants every NFS advanced setting in one request, custom_port_enable as a boolean"}
	afpCodes  = map[int]string{CodeAFPBadRequest: "the request is missing a parameter DSM needs, such as enable_afp"}
	ftpCodes  = map[int]string{CodeFTPBadRequest: "the request is missing a parameter DSM needs, such as enable_ftp, or has an empty ext_ip", CodeFTPBadTimeout: "the idle timeout is not 1 to 7200 seconds", CodeFTPPort: "the FTP port is invalid or in use", CodeFTPPassivePorts: "the passive port range is invalid or in use"}
	sftpCodes = map[int]string{CodeFTPBadRequest: "the request is missing a parameter DSM needs, such as enable", CodeSFTPPort: "the SFTP port is invalid or in use"}
	secCodes  = map[int]string{CodeFTPAnonymousShare: "the anonymous root shared folder is not one anonymous FTP may use"}
	tftpCodes = map[int]string{
		CodeTFTPNoRoot:      "TFTP cannot run without a root folder",
		CodeTFTPClientRange: "the client range is not two IPv4 addresses",
		CodeTFTPRootPath:    "the TFTP root folder is empty, starts with a slash, or does not exist",
	}
	rsyncCodes = map[int]string{CodeRsyncNoUser: "no such user or rsync account", CodeRsyncAccountExists: "the user already has an rsync account"}
	logCodes   = map[int]string{CodeTransferLogProtocol: "DSM keeps per-operation levels for SMB (cifs) only"}
)

// Group is one setting group: a get and a set on one API, with the
// parameters both always carry (such as protocol for transfer-log levels).
type Group struct {
	Get, Set client.Method
	Fixed    client.Params
	// Required are the keys every set carries besides the ones it changes:
	// DSM refuses a set without them, or reads their absence as a change.
	Required []string
	// Flags are the keys DSM answers as 0 or 1 and takes only as a boolean.
	Flags []string
}

func read(api, name string, versions ...int) client.Method {
	return client.Method{API: api, Name: name, Versions: versions, Format: client.FormatJSON, Kind: client.KindRead}
}

func write(api, name string, codes map[int]string, checks []client.Check, versions ...int) client.Method {
	return client.Method{
		API: api, Name: name, Versions: versions, Format: client.FormatJSON, Kind: client.KindWrite,
		Settings: true, Codes: codes, Checks: checks,
	}
}

// The setting groups. Every get answers a flat object; a set takes a subset
// of its keys and keeps the others, with these exceptions. Required and Flags
// describe the first three: SMB, NFS, AFP, FTP and SFTP refuse a set without
// their service's enable flag (see the codes); NFS advanced wants the whole
// dialog, custom_port_enable as a boolean; NetworkBackup reads a set without
// enable as enable: false. set_level keeps exactly the levels it is sent; FTP
// refuses an empty ext_ip, SMB ignores an empty vetofile and TFTP refuses an
// empty root_path, so none of the three can be cleared. The UI uses v1 for
// AFP, so the provider does too; SMB, NFS and FTP use v3, whose keys the
// provider maps.
var (
	SMB = Group{Get: read(APISMB, "get", 3), Set: write(APISMB, "set", smbCodes, nil, 3), Required: []string{"enable_samba"}}
	NFS = Group{Get: read(APINFS, "get", 3), Set: write(APINFS, "set", nfsCodes, nil, 3), Required: []string{"enable_nfs"}}
	// NFSAdvanced shares nfs_v4_domain, read_size, write_size and
	// unix_pri_enable with NFS get. It does not need NFS's enable_nfs, which
	// DSM's own page adds.
	NFSAdvanced = Group{
		Get: read(APINFSAdvanced, "get", 1), Set: write(APINFSAdvanced, "set", advCodes, nil, 1),
		Required: []string{"custom_port_enable", "statd_port", "nlm_port", "read_size", "write_size", "nfs_v4_domain", "unix_pri_enable"},
		Flags:    []string{"custom_port_enable"},
	}
	AFP = Group{Get: read(APIAFP, "get", 1), Set: write(APIAFP, "set", afpCodes, nil, 1), Required: []string{"enable_afp"}}
	FTP = Group{Get: read(APIFTP, "get", 3), Set: write(APIFTP, "set", ftpCodes, nil, 3), Required: []string{"enable_ftp", "enable_ftps"}}
	// SFTP's page sends the port with every write. The one DSM has goes
	// back, so a write never moves the listener of DSM's SSH server.
	SFTP = Group{Get: read(APISFTP, "get", 1), Set: write(APISFTP, "set", sftpCodes, nil, 1), Required: []string{"enable", "portnum"}}
	// FTPSecurity's anonymous_chroot_share names a shared folder.
	FTPSecurity = Group{Get: read(APIFTPSecurity, "get", 1), Set: write(APIFTPSecurity, "set", secCodes,
		[]client.Check{{Param: "anonymous_chroot_share", Is: client.IsName, Optional: true}}, 1)}
	// FTPChroot is load/save of the whole ordered rule list; each rule names
	// a user or group and a path, /home or /<shared folder>.
	FTPChroot = Group{Get: read(APIFTPChroot, "load", 2), Set: write(APIFTPChroot, "save", nil, []client.Check{
		{Param: "rules", At: "[].name", Is: client.IsName, Optional: true},
		{Param: "rules", At: "[].path", Is: client.IsNASPath, Optional: true},
	}, 2)}
	Rsync       = Group{Get: read(APIRsync, "get", 1), Set: write(APIRsync, "set", nil, nil, 1), Required: []string{"enable", "enable_rsync_account"}}
	WSDiscovery = Group{Get: read(APIWSDiscovery, "get", 1), Set: write(APIWSDiscovery, "set", nil, nil, 1)}
	// TimeMachine's time_machine_shares names shared folders.
	TimeMachine = Group{Get: read(APIServiceDiscovery, "get", 1), Set: write(APIServiceDiscovery, "set", nil,
		[]client.Check{{Param: "time_machine_shares", At: "[]", Is: client.IsName, Optional: true}}, 1)}
	TransferLog = Group{Get: read(APITransferLog, "get", 1), Set: write(APITransferLog, "set", nil, nil, 1)}
	// TransferLogLevels are the per-operation SMB levels.
	TransferLogLevels = Group{
		Get:   client.Method{API: APITransferLog, Name: "get_level", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: logCodes},
		Set:   write(APITransferLog, "set_level", logCodes, nil, 1),
		Fixed: client.Params{"protocol": "cifs"},
	}
	// TFTP's root_path is a folder without its leading slash, such as
	// share/folder, so the guard reads it as a name starting with the
	// shared folder's.
	TFTP        = Group{Get: read(APITFTP, "get", 1), Set: write(APITFTP, "set", tftpCodes, []client.Check{{Param: "root_path", Is: client.IsName, Optional: true}}, 1)}
	ReflinkCopy = Group{Get: read(APIReflinkCopy, "get", 1), Set: write(APIReflinkCopy, "set", nil, nil, 1)}
	// MSDFS is the whole list of DFS links: get answers {max_rules, rules},
	// set takes {rules}. Each rule is a link named link_name in the folder
	// link_to (a NAS path) to source_folder, \\server\share.
	MSDFS = Group{Get: read(APIMSDFS, "get", 1), Set: write(APIMSDFS, "set", nil, []client.Check{
		{Param: "rules", At: "[].link_to", Is: client.IsNASPath, Optional: true},
		{Param: "rules", At: "[].link_name", Is: client.IsLeaf, Optional: true},
	}, 1)}
)

// MethodFTPShares lists the shared folders anonymous FTP users may be
// confined to: {share: [names]}.
var MethodFTPShares = read(APIFTPSecurity, "list_ftp_share", 1)

// Rsync accounts: list answers {account_list: [{name, description}]}, without
// a total; create and set take {name, password}, the password in plain text;
// delete takes {name_list}. Deleting a DSM user deletes its account.
var (
	MethodRsyncAccountList   = read(APIRsyncAccount, "list", 1)
	MethodRsyncAccountCreate = client.Method{
		API: APIRsyncAccount, Codes: rsyncCodes, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}
	MethodRsyncAccountSet = client.Method{
		API: APIRsyncAccount, Codes: rsyncCodes, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}
	MethodRsyncAccountDelete = client.Method{
		API: APIRsyncAccount, Codes: rsyncCodes, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite,
		Checks: []client.Check{{Param: "name_list", At: "[]", Is: client.IsName}},
	}
)

// Groups lists every setting group the family reads and writes.
var Groups = []Group{SMB, NFS, NFSAdvanced, AFP, FTP, SFTP, FTPSecurity, FTPChroot, Rsync, WSDiscovery, TimeMachine, TransferLog, TransferLogLevels, TFTP, ReflinkCopy, MSDFS}

// Methods lists every method the family calls.
var Methods = func() []client.Method {
	out := []client.Method{MethodFTPShares, MethodRsyncAccountList, MethodRsyncAccountCreate, MethodRsyncAccountSet, MethodRsyncAccountDelete}
	for _, g := range Groups {
		out = append(out, g.Get, g.Set)
	}

	return out
}()
