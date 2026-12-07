package provider_test

import (
	"context"
	"fmt"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/tfversion"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// probeAction is a test-only action: it counts its invocations and whether
// each had the provider's client.
type probeAction struct {
	data    *kit.ProviderData
	invoked *atomic.Int32
	client  *atomic.Int32
	message *atomic.Value
}

func (a *probeAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_test_probe"
}

func (a *probeAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Counts its invocations.",
		Attributes: map[string]schema.Attribute{
			"message": schema.StringAttribute{Description: "Any text.", Required: true},
		},
	}
}

func (a *probeAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	a.data = data
}

func (a *probeAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var message types.String

	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("message"), &message)...)
	a.message.Store(message.ValueString())
	a.invoked.Add(1)

	if a.data != nil && a.data.Client != nil {
		a.client.Add(1)
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "probed"})

	if message.ValueString() == "fail" {
		resp.Diagnostics.AddError("Probe failed", "The configuration asked it to.")
	}
}

// TestActionTrigger runs a test-only action through a resource's lifecycle
// action_trigger: actions are registered, configured with the provider's
// client, and invoked by Terraform during apply.
func TestActionTrigger(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	var invoked, withClient atomic.Int32
	var message atomic.Value

	family := kit.Family{Actions: []func() action.Action{func() action.Action {
		return &probeAction{invoked: &invoked, client: &withClient, message: &message}
	}}}

	resource.UnitTest(t, resource.TestCase{
		TerraformVersionChecks:   []tfversion.TerraformVersionCheck{tfversion.SkipBelow(tfversion.Version1_14_0)},
		ProtoV6ProviderFactories: acctest.Factories(acctest.FakeEnv(f), provider.WithFamily(family)),
		Steps: []resource.TestStep{
			{Config: acctest.FakeConfig(f, probeConfig("hello", "one", "after_create"))},
			{
				// An action's error fails the apply that triggered it.
				Config:      acctest.FakeConfig(f, probeConfig("fail", "two", "after_update")),
				ExpectError: regexp.MustCompile(`Probe failed`),
			},
		},
	})

	if invoked.Load() != 2 || withClient.Load() != 2 || message.Load() != "fail" {
		t.Errorf("the action ran %d times, %d with the client, last message %v; want twice, with the client, fail", invoked.Load(), withClient.Load(), message.Load())
	}
}

func probeConfig(message, input, event string) string {
	return fmt.Sprintf(`
action "synology_test_probe" "this" {
  config {
    message = %q
  }
}

resource "terraform_data" "trigger" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [%s]
      actions = [action.synology_test_probe.this]
    }
  }
}
`, message, input, event)
}
