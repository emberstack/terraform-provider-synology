// Package iscsi holds synology_iscsi_lun, synology_iscsi_target,
// synology_iscsi_luns and synology_iscsi_targets: iSCSI LUNs, targets and
// the LUNs each target presents.
package iscsi

import (
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a LUN or
// target write.
const readBackBudget = 60 * time.Second

// deleteBudget bounds how long a LUN delete waits for DSM to stop listing
// the LUN, which it lists as deleting meanwhile.
const deleteBudget = 5 * time.Minute

// Family registers this package's resources and data sources with the
// provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewISCSILUNResource,
		NewISCSITargetResource,
	},
	DataSources: []func() datasource.DataSource{
		NewISCSILUNsDataSource,
		NewISCSITargetsDataSource,
	},
}
