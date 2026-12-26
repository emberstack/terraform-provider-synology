package quota

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
)

// NewQuotaUserDataSource returns the synology_quota_user data source.
func NewQuotaUserDataSource() datasource.DataSource {
	return &quotaDataSource{kind: dsmquota.User}
}
