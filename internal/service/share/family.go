package share

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources, data sources and actions with
// the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewSharePermissionsResource,
		NewShareResource,
	},
	DataSources: []func() datasource.DataSource{
		NewShareDataSource,
		NewSharePermissionsDataSource,
		NewShareSnapshotsDataSource,
		NewSharesDataSource,
	},
	Actions: []func() action.Action{
		NewSharePermissionReportAction,
		NewShareRecycleBinEmptyAction,
	},
}
