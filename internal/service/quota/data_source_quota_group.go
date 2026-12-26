package quota

import (
	"github.com/hashicorp/terraform-plugin-framework/datasource"

	dsmquota "github.com/emberstack/terraform-provider-synology/internal/dsm/quota"
)

// NewQuotaGroupDataSource returns the synology_quota_group data source.
func NewQuotaGroupDataSource() datasource.DataSource {
	return &quotaDataSource{kind: dsmquota.Group}
}
