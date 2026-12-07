// Package fileservice holds the resources of Control Panel > File Services:
// one settings resource per setting group (synology_fileservice_smb, _nfs,
// _nfs_advanced, _afp, _ftp, _ftp_security, _ftp_chroot_rules, _sftp,
// _rsync, _ws_discovery, _transfer_log, _time_machine, _tftp,
// _reflink_copy, _smb_dfs_links), and synology_fileservice_rsync_account.
package fileservice

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewFileServiceAFPResource,
		NewFileServiceFTPChrootRulesResource,
		NewFileServiceFTPResource,
		NewFileServiceFTPSecurityResource,
		NewFileServiceNFSAdvancedResource,
		NewFileServiceNFSResource,
		NewFileServiceReflinkCopyResource,
		NewFileServiceRsyncAccountResource,
		NewFileServiceRsyncResource,
		NewFileServiceSFTPResource,
		NewFileServiceSMBDFSLinksResource,
		NewFileServiceSMBResource,
		NewFileServiceTFTPResource,
		NewFileServiceTimeMachineResource,
		NewFileServiceTransferLogResource,
		NewFileServiceWSDiscoveryResource,
	},
}
