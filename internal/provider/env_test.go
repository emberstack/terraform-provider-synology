package provider_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/provider"
)

func TestWriteAllowFromEnv(t *testing.T) {
	t.Parallel()

	env := func(allow string) provider.Env {
		return func(name string) (string, bool) {
			if name == provider.EnvAccWriteAllow {
				return allow, true
			}

			return "", false
		}
	}

	good := map[string]map[string][]string{
		"":       {},
		" ; ":    {},
		"image=": {},
		"image=busybox, hello-world:latest ;package=PDFViewer": {"image": {"busybox", "hello-world:latest"}, "package": {"PDFViewer"}},
		"image=a;image=b": {"image": {"a", "b"}},
	}

	for raw, want := range good {
		cfg, err := provider.ClientConfigFromEnv(env(raw))
		if err != nil || !reflect.DeepEqual(cfg.WriteAllow, want) {
			t.Errorf("%q: %v, %v; want %v", raw, cfg.WriteAllow, err, want)
		}
	}

	for _, raw := range []string{"busybox", "=busybox", "Image=busybox", "image busybox", "im age=x"} {
		if _, err := provider.ClientConfigFromEnv(env(raw)); err == nil || !strings.Contains(err.Error(), provider.EnvAccWriteAllow) {
			t.Errorf("%q: %v; want an error naming the variable", raw, err)
		}
	}
}
