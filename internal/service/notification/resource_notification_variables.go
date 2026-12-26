package notification

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// NewNotificationVariablesResource returns the
// synology_notification_variables resource.
func NewNotificationVariablesResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName:    "notification_variables",
		Group:       "notification_variables",
		Kind:        "notification variables",
		Description: "The values DSM puts into notification messages (Control Panel > Notification > Advanced > Variables).",
		Settings: []settingsgroup.Setting{
			{Name: "company_name", Kind: settingsgroup.String, Description: "The name messages use for this DSM or its owner (`%COMPANY_NAME%`)."},
			{Name: "url", Kind: settingsgroup.String, Description: "The address messages link to (`%HTTP_URL%`), such as `https://nas.example.com:5001`; empty for none."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			vars, err := dsmnotification.GetVariables(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.StringValue(v, "company_name", vars.CompanyName)
			settingsgroup.StringValue(v, "url", vars.URL)

			return v, nil
		},
		Send: func(ctx context.Context, c *client.Client, _, changed settingsgroup.Values, _ map[string]string) error {
			return dsmnotification.SetVariables(ctx, c, dsmnotification.Variables{CompanyName: settingsgroup.StringOf(changed, "company_name"), URL: settingsgroup.StringOf(changed, "url")})
		},
	})
}
