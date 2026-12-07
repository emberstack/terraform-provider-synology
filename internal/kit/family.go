package kit

import (
	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Family is what a service package registers with the provider: the
// constructors of its resources, data sources and actions.
type Family struct {
	Resources   []func() resource.Resource
	DataSources []func() datasource.DataSource
	// Actions run on demand (Terraform 1.14 or later): from a resource's
	// lifecycle action_trigger, or with terraform apply -invoke.
	Actions []func() action.Action
}
