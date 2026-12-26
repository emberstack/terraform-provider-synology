package acctest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

// Acceptance tests run against the DSM the process environment names, the
// way Terraform runs the provider. Read tests change nothing. Write tests are
// opt-in twice and only ever touch objects they create:
//   - every name starts with Prefix and a random per-test token;
//   - SYNOLOGY_ACC_WRITE_PREFIX must equal Prefix, which makes the client
//     refuse any write to another name before it is sent;
//   - Prefix leftovers are swept before and after each test, also on failure.
//
// Tests in one package run one at a time, and packages must run one at a time
// too (go test -p 1): they share one DSM and sweep each other's leftovers.
const (
	// Prefix starts the name of every object a write test creates.
	Prefix = dsmtest.Prefix
	// EnvWrite must be 1 for write tests to run.
	EnvWrite = "SYNOLOGY_ACC_WRITE"
	// EnvShareVolume is the volume write tests create shared folders on.
	EnvShareVolume = "SYNOLOGY_ACC_SHARE_VOLUME"
)

// LiveFactories are provider factories for a provider that reads the process
// environment.
func LiveFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		provider.TypeName: providerserver.NewProtocol6WithError(provider.New("test")()),
	}
}

// LiveConfig returns body with an empty provider block: the connection comes
// from the environment.
func LiveConfig(body string) string {
	return "\nprovider \"synology\" {}\n" + body
}

// PreCheck skips the test unless acceptance tests were asked for.
func PreCheck(t *testing.T) {
	t.Helper()

	if os.Getenv("TF_ACC") == "" || os.Getenv(provider.EnvEndpoint) == "" {
		t.Skip("TF_ACC and " + provider.EnvEndpoint + " are not set")
	}
}

// PreCheckWrite skips the test unless write acceptance tests were asked for,
// and fails it when the write guard is not set.
func PreCheckWrite(t *testing.T) {
	t.Helper()
	PreCheck(t)

	if os.Getenv(EnvWrite) != "1" {
		t.Skip(EnvWrite + "=1 is not set; write acceptance tests are opt-in")
	}

	if os.Getenv(provider.EnvAccWritePrefix) != Prefix {
		t.Fatalf("write acceptance tests need %s=%s, so the client refuses writes to anything else", provider.EnvAccWritePrefix, Prefix)
	}
}

// Client returns a client for the DSM the environment names, configured the
// way the provider configures itself from the same variables, with the write
// guard on. It signs out when the test ends.
func Client(t *testing.T) *client.Client {
	t.Helper()

	cfg, err := provider.ClientConfigFromEnv(os.LookupEnv, "acctest")
	if err != nil {
		t.Fatal(err)
	}

	cfg.WritePrefix = Prefix

	c, err := client.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.Close(ctx)
	})

	return c
}

// Token returns eight random hex characters that tell this test's objects
// apart from any other run's.
func Token(t *testing.T) string {
	t.Helper()

	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}

	return hex.EncodeToString(b)
}

// Kind is one kind of object write tests create, sweep and check for strays.
type Kind struct {
	Name   string
	Names  func(context.Context, *client.Client) ([]string, error)
	Delete func(context.Context, *client.Client, string) error
	Find   func(context.Context, *client.Client, string) (bool, error)
	// Before are kinds swept before this one, because objects of theirs
	// live inside objects of this kind.
	Before []Kind
}

// The kinds write tests create.
var (
	Groups = Kind{Name: "group", Names: dsmgroup.Names, Delete: dsmgroup.Delete, Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmgroup.Find(ctx, c, name)
		return found, err
	}}
	Users = Kind{Name: "user", Names: dsmuser.Names, Delete: dsmuser.Delete, Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmuser.Find(ctx, c, name)
		return found, err
	}}
	Shares = Kind{Name: "shared folder", Names: dsmshare.Names, Delete: dsmshare.Delete, Find: func(ctx context.Context, c *client.Client, name string) (bool, error) {
		_, found, err := dsmshare.Find(ctx, c, name)
		return found, err
	}, Before: []Kind{ContainerProjects}}
)

// Setup prepares a write test: it checks the opt-ins, sweeps leftovers of the
// given kinds, and registers the sweep, the stray check and sign-out to run
// after the test, whatever its outcome. It returns a client and this test's
// token; name objects Prefix + token + a suffix.
func Setup(t *testing.T, kinds ...Kind) (*client.Client, string) {
	t.Helper()
	PreCheckWrite(t)

	c := Client(t)
	token := Token(t)
	kinds = withBefore(kinds)

	// Stop before Terraform runs against a DSM the test cannot even list.
	for _, k := range kinds {
		if err := sweep(t, c, k); err != nil {
			t.Fatalf("sweep before the test: %v", err)
		}
	}

	t.Cleanup(func() {
		for _, k := range kinds {
			if err := sweep(t, c, k); err != nil {
				t.Errorf("sweep after the test: %v", err)
			}

			reportStrays(t, c, token, k)
		}

		// The provider instances Terraform ran in this process signed in
		// too; sign them all out.
		client.CloseAll(5 * time.Second)
	})

	return c, token
}

// CheckGone returns a CheckDestroy function that reads DSM and fails when an
// object of kind k with one of names is still there. The sweep after the test
// deletes leftovers without failing, so it cannot tell that a destroy missed
// one.
func CheckGone(c *client.Client, k Kind, names ...string) func(*terraform.State) error {
	return func(*terraform.State) error {
		var left []string

		for _, name := range names {
			found, err := k.Find(context.Background(), c, name)
			if err != nil {
				return fmt.Errorf("looking for %s %s after destroy: %w", k.Name, name, err)
			}

			if found {
				left = append(left, name)
			}
		}

		if len(left) > 0 {
			return fmt.Errorf("destroy left %s %s in DSM", k.Name, strings.Join(left, ", "))
		}

		return nil
	}
}

// withBefore puts every kind's Before kinds ahead of it, once each.
func withBefore(kinds []Kind) []Kind {
	var out []Kind

	seen := map[string]bool{}

	var add func(k Kind)
	add = func(k Kind) {
		for _, b := range k.Before {
			add(b)
		}

		if !seen[k.Name] {
			seen[k.Name] = true
			out = append(out, k)
		}
	}

	for _, k := range kinds {
		add(k)
	}

	return out
}

// sweep deletes every object of kind k whose name starts with Prefix and
// confirms each is gone. The client's write guard backs this up: it refuses
// any other name.
func sweep(t *testing.T, c *client.Client, k Kind) error {
	t.Helper()

	ctx := context.Background()

	names, err := k.Names(ctx, c)
	if err != nil {
		return fmt.Errorf("listing %ss: %w", k.Name, err)
	}

	var failed []string

	for _, name := range names {
		if !strings.HasPrefix(name, Prefix) {
			continue
		}

		writeErr := k.Delete(ctx, c, name)
		gone, err := kit.Converge(ctx, 15*time.Second, func(ctx context.Context) (bool, error) {
			found, err := k.Find(ctx, c, name)
			return !found, err
		})

		if err != nil || !gone {
			t.Logf("sweep: %s %s is still there (delete: %v, read: %v)", k.Name, name, writeErr, err)
			failed = append(failed, name)

			continue
		}

		t.Logf("sweep: deleted leftover %s %s", k.Name, name)
	}

	if len(failed) > 0 {
		return fmt.Errorf("could not delete %s %s; remove them by hand in DSM", k.Name, strings.Join(failed, ", "))
	}

	return nil
}

// reportStrays flags objects that carry this test's token but not the prefix,
// for example if DSM stored a name differently. The guard cannot delete those,
// so they are reported for manual removal.
func reportStrays(t *testing.T, c *client.Client, token string, k Kind) {
	t.Helper()

	names, err := k.Names(context.Background(), c)
	if err != nil {
		t.Errorf("checking for stray %ss: %v", k.Name, err)
		return
	}

	for _, name := range names {
		if strings.Contains(name, token) && !strings.HasPrefix(name, Prefix) {
			t.Errorf("%s %q carries this test's token %s; remove it by hand in DSM", k.Name, name, token)
		}
	}
}

// ShareVolume returns the volume write tests create shared folders on:
// SYNOLOGY_ACC_SHARE_VOLUME, or /volume1. It fails the test unless an existing
// shared folder already lives there, so a mistyped volume never gets one.
func ShareVolume(t *testing.T, c *client.Client) string {
	t.Helper()

	volume := os.Getenv(EnvShareVolume)
	if volume == "" {
		volume = "/volume1"
	}

	shares, err := dsmshare.List(context.Background(), c)
	if err != nil {
		t.Fatalf("listing shared folders: %v", err)
	}

	for _, s := range shares {
		if s.Volume != nil && *s.Volume == volume {
			return volume
		}
	}

	t.Fatalf("no shared folder lives on %s yet; create one there in DSM, or set %s to a volume that has one", volume, EnvShareVolume)

	return ""
}
