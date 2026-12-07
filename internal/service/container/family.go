package container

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
		NewContainerImageResource,
		NewContainerNetworkResource,
		NewContainerProjectResource,
		NewContainerRegistryResource,
	},
	DataSources: []func() datasource.DataSource{
		NewContainerImagesDataSource,
		NewContainerNetworksDataSource,
		NewContainerProjectsDataSource,
		NewContainerRegistriesDataSource,
	},
	Actions: []func() action.Action{
		NewContainerRestartAction,
		NewContainerStartAction,
		NewContainerStopAction,
	},
}
