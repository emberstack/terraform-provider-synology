package group

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources and data sources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewGroupResource,
		NewGroupMembersResource,
	},
	DataSources: []func() datasource.DataSource{
		NewGroupDataSource,
		NewGroupsDataSource,
	},
}
