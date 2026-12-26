// Package acctest is the harness the provider's tests share. Offline tests run
// Terraform against a fake DSM (dsmfake) with a provider that reads the test's
// own environment, so they run in parallel. Acceptance tests (TestAcc*) run
// against a real or virtual DSM named by the process environment; see live.go.
package acctest

import (
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// Factories returns provider factories whose provider reads its environment
// variables from env instead of the process environment, and gives up on a
// read-back after a second, which is plenty for the fake DSM. opts change the
// provider further.
func Factories(env map[string]string, opts ...provider.Option) map[string]func() (tfprotov6.ProviderServer, error) {
	lookup := func(name string) (string, bool) {
		v, ok := env[name]
		return v, ok
	}

	opts = append([]provider.Option{provider.WithEnv(lookup), provider.WithReadBackBudget(time.Second)}, opts...)

	return map[string]func() (tfprotov6.ProviderServer, error){
		provider.TypeName: providerserver.NewProtocol6WithError(provider.New("test", opts...)()),
	}
}

// FakeEnv is the environment a provider under test reads for f: its username
// and password, plus extra name, value pairs.
func FakeEnv(f *dsmfake.Fake, extra ...string) map[string]string {
	env := map[string]string{
		provider.EnvUsername: f.Username,
		provider.EnvPassword: f.Password,
	}

	for i := 0; i+1 < len(extra); i += 2 {
		env[extra[i]] = extra[i+1]
	}

	return env
}

// CheckedEnv is FakeEnv for a test that also compares the fake's replies with
// DSM's: it records their shapes, and when the test ends reports every one DSM
// was never recorded giving (dsmtest.CheckServiceShapes). exempt names methods,
// such as "SYNO.Core.Group.create", whose replies were never recorded.
func CheckedEnv(t *testing.T, f *dsmfake.Fake, exempt ...string) map[string]string {
	t.Helper()

	dir := t.TempDir()
	t.Cleanup(func() { dsmtest.CheckServiceShapes(t, dir, exempt...) })

	return FakeEnv(f, provider.EnvRecordShapes, dir)
}

// FakeFactories are Factories for f's credentials.
func FakeFactories(f *dsmfake.Fake) map[string]func() (tfprotov6.ProviderServer, error) {
	return Factories(FakeEnv(f))
}

// FakeConfig returns body with a provider block that points at f.
func FakeConfig(f *dsmfake.Fake, body string) string {
	return `
provider "synology" {
  endpoint             = "` + f.URL() + `"
  insecure_skip_verify = true
}
` + body
}
