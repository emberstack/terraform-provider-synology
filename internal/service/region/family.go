// Package region holds synology_time, synology_time_zones, synology_region
// and synology_time_server: Control Panel > Regional Options.
package region

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources and data sources with the
// provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewRegionResource,
		NewTimeResource,
		NewTimeServerResource,
	},
	DataSources: []func() datasource.DataSource{
		NewTimeZonesDataSource,
	},
}
