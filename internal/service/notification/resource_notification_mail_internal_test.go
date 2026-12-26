package notification

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// A write sends enable_oauth as DSM has it. The resource's Check refuses to
// write while it is on, so no Terraform run can show this.
func TestNotificationMailKeepsOAuth(t *testing.T) {
	t.Parallel()

	const api = "SYNO.Core.Notification.Mail.Conf"

	f := dsmfake.New(t)
	f.ChangeSetting(api, "enable_oauth", true)

	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	current, err := readMail(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	changed := settingsgroup.Values{"subject_prefix": "[NAS]"}
	if err := dsmnotification.SetMail(ctx, c, mailOf(changed), mailOf(current), nil); err != nil {
		t.Fatal(err)
	}

	got := f.Settings(api)
	if got["subject_prefix"] != "[NAS]" || got["enable_oauth"] != true {
		t.Errorf("DSM has subject_prefix %v and enable_oauth %v, want the new prefix and OAuth still on", got["subject_prefix"], got["enable_oauth"])
	}
}
