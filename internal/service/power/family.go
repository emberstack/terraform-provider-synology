// Package power holds synology_power_recovery,
// synology_power_disk_hibernation and synology_power_hardware: Control Panel >
// Hardware & Power.
package power

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewPowerDiskHibernationResource,
		NewPowerHardwareResource,
		NewPowerRecoveryResource,
	},
}
