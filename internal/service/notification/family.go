// Package notification holds synology_notification_mail,
// synology_notification_webhook, synology_notification_rule_template and
// synology_notification_variables: Control Panel > Notification.
package notification

import (
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewNotificationMailResource,
		NewNotificationRuleTemplateResource,
		NewNotificationVariablesResource,
		NewNotificationWebhookResource,
	},
}
