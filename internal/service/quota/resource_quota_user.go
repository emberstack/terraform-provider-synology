package quota

import (
	"github.com/hashicorp/terraform-plugin-framework/resource"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
)

// NewQuotaUserResource returns the synology_quota_user resource.
func NewQuotaUserResource() resource.Resource {
	return &quotaResource{kind: dsmquota.User}
}
