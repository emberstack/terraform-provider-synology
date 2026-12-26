package quota

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
)

// NewQuotaGroupResource returns the synology_quota_group resource.
func NewQuotaGroupResource() resource.Resource {
	return &quotaResource{kind: dsmquota.Group}
}
