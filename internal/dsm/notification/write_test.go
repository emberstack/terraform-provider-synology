package notification_test

import (
	"context"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// DSM wants the whole mail form: a field neither the change nor DSM's settings
// have is an error, never a zero value, and nothing is sent.
func TestNotificationSetMailIncomplete(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	c, _ := dsmtest.FakeClient(t, f)
	ctx := context.Background()

	whole, err := notification.GetMail(ctx, c)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		drop func(m *notification.Mail)
		set  notification.Mail
	}{
		"port":           {func(m *notification.Mail) { m.Port = nil }, notification.Mail{SenderName: ptr("x")}},
		"subject_prefix": {func(m *notification.Mail) { m.SubjectPrefix = nil }, notification.Mail{SenderName: ptr("x")}},
		"enable_oauth":   {func(m *notification.Mail) { m.OAuth = nil }, notification.Mail{SenderName: ptr("x")}},
		"user":           {func(m *notification.Mail) { m.AuthUser = nil }, notification.Mail{AuthEnabled: ptr(true)}},
	}

	for field, tc := range cases {
		current := whole
		tc.drop(&current)

		err := notification.SetMail(ctx, c, tc.set, current, nil)
		if err == nil || !strings.HasSuffix(err.Error(), "lack "+field) || client.OutcomeUnknown(err) {
			t.Errorf("a set without %s answered %v; want an error that names it and says nothing was sent", field, err)
		}
	}

	if n := f.Calls(notification.MethodMailSet.API + ".set"); n != 0 {
		t.Errorf("%d set calls; an incomplete form must not be sent", n)
	}
}
