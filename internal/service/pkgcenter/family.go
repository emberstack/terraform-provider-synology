// Package pkgcenter holds Package Center's resources and data sources:
// synology_package, synology_package_settings, synology_packages,
// synology_package_catalog and synology_package_eula.
package pkgcenter

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources and data sources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewPackageResource,
		NewPackageSettingsResource,
	},
	DataSources: []func() datasource.DataSource{
		NewPackageCatalogDataSource,
		NewPackageEulaDataSource,
		NewPackagesDataSource,
	},
}
