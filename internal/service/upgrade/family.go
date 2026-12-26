// Package upgrade holds synology_dsm_update: Control Panel > Update & Restore
// > DSM Update > Update Settings.
package upgrade

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewDSMUpdateResource,
	},
}
