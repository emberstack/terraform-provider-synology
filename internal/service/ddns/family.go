package ddns

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's data sources with the provider.
var Family = kit.Family{
	DataSources: []func() datasource.DataSource{
		NewDDNSExternalIPDataSource,
		NewDDNSInterfacesDataSource,
	},
}
