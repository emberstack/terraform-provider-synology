package task

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Family registers this package's resources, data source and action with the
// provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewTaskScheduledScriptResource,
		NewTaskTriggeredScriptResource,
	},
	DataSources: []func() datasource.DataSource{
		NewTaskScheduledScriptDataSource,
		NewTaskTriggeredScriptDataSource,
		NewTasksDataSource,
	},
	Actions: []func() action.Action{
		NewTaskRunAction,
	},
}
