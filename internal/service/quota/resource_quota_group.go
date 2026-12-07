package quota

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
)

// NewQuotaGroupResource returns the synology_quota_group resource. It is the
// user quota resource with a group as its principal (resource_quota_user.go).
func NewQuotaGroupResource() resource.Resource {
	return &quotaResource{kind: dsmquota.Group}
}
