// Package support holds synology_support_access: what lets Synology reach the
// DSM or receive data from it.
package support

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{NewSupportAccessResource},
}
