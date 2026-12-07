package acl

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resource and data source with the provider.
var Family = kit.Family{
	Resources:   []func() resource.Resource{NewACLResource},
	DataSources: []func() datasource.DataSource{NewACLDataSource},
}
