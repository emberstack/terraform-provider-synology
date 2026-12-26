package notification_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	mailAPI      = "SYNO.Core.Notification.Mail.Conf"
	webhookAPI   = "SYNO.Core.Notification.Push.Webhook.Provider"
	templateAPI  = "SYNO.Core.Notification.Advance.FilterSettings.Template"
	variablesAPI = "SYNO.Core.Notification.Advance.Variables"
)

func holds(f *dsmfake.Fake, api, key string, want any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if got := f.Settings(api)[key]; fmt.Sprint(got) != fmt.Sprint(want) {
			return fmt.Errorf("DSM %s %s = %v, want %v", api, key, got, want)
		}

		return nil
	}
}

func check(cond func() bool, format string, args ...any) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if !cond() {
			return fmt.Errorf(format, args...)
		}

		return nil
	}
}

func str(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }

func number(v int) tftypes.Value { return tftypes.NewValue(tftypes.Number, v) }

// checkConfig validates a configuration of r with values, every other
// attribute null, and fails the test unless its one error has detail in its
// text, or, when detail is empty, unless there is none. It never reaches DSM.
func checkConfig(t *testing.T, r fwresource.Resource, values map[string]tftypes.Value, detail string) {
	t.Helper()

	v, ok := r.(fwresource.ResourceWithValidateConfig)
	if !ok {
		t.Fatal("the resource does not validate its configuration")
	}

	ctx := context.Background()

	var s fwresource.SchemaResponse

	r.Schema(ctx, fwresource.SchemaRequest{}, &s)

	typ, ok := s.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("the schema's type is not an object")
	}

	attrs := map[string]tftypes.Value{}

	for name, at := range typ.AttributeTypes {
		attrs[name] = tftypes.NewValue(at, nil)
		if v, ok := values[name]; ok {
			attrs[name] = v
		}
	}

	var resp fwresource.ValidateConfigResponse

	config := tfsdk.Config{Schema: s.Schema, Raw: tftypes.NewValue(typ, attrs)}
	v.ValidateConfig(ctx, fwresource.ValidateConfigRequest{Config: config}, &resp)

	errs := resp.Diagnostics.Errors()

	switch {
	case detail == "" && len(errs) > 0:
		t.Errorf("unexpected errors: %v", errs)
	case detail != "" && (len(errs) != 1 || !strings.Contains(errs[0].Detail(), detail)):
		t.Errorf("errors %v, want one that says %q", errs, detail)
	}
}
