package provider_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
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
		cfg, err := provider.ClientConfigFromEnv(env(raw), "test")
		if err != nil || !reflect.DeepEqual(cfg.WriteAllow, want) {
			t.Errorf("%q: %v, %v; want %v", raw, cfg.WriteAllow, err, want)
		}
	}

	for _, raw := range []string{"busybox", "=busybox", "Image=busybox", "image busybox", "im age=x"} {
		if _, err := provider.ClientConfigFromEnv(env(raw), "test"); err == nil || !strings.Contains(err.Error(), provider.EnvAccWriteAllow) {
			t.Errorf("%q: %v; want an error naming the variable", raw, err)
		}
	}
}

// mapEnv is an environment that holds vars only.
func mapEnv(vars map[string]string) provider.Env {
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

func TestClientConfigFromEnv(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	passwordFile := func(name, content string) string {
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		return file
	}

	for name, tc := range map[string]struct{ variable, value, want string }{
		"unreadable password file":  {provider.EnvPasswordFile, filepath.Join(dir, "missing"), "cannot be read"},
		"password file is a folder": {provider.EnvPasswordFile, dir, "cannot be read: it is not a regular file"},
		"empty password file":       {provider.EnvPasswordFile, passwordFile("empty", "\r\n"), "is empty"},
		"only a byte order mark":    {provider.EnvPasswordFile, passwordFile("mark", "\ufeff\r\n"), "is empty"},
		"UTF-16 password file":      {provider.EnvPasswordFile, passwordFile("utf16", "\xff\xfep\x00w\x00"), "holds a NUL byte"},
		"oversize password file":    {provider.EnvPasswordFile, passwordFile("oversize", strings.Repeat("p", 4097)), "is larger than 4096 bytes"},
		"not a boolean":             {provider.EnvInsecureSkipVerify, "maybe", `SYNOLOGY_INSECURE_SKIP_VERIFY="maybe" is not a boolean`},
		"not a timeout":             {provider.EnvTimeout, "soon", "not a positive Go duration"},
		"empty write prefix":        {provider.EnvAccWritePrefix, "", "SYNOLOGY_ACC_WRITE_PREFIX is set but empty"},
	} {
		if _, err := provider.ClientConfigFromEnv(mapEnv(map[string]string{tc.variable: tc.value}), "test"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want it to say %q", name, err, tc.want)
		}
	}

	// A byte order mark and the last line's end are not part of the password;
	// everything else is, also at the size limit.
	for content, want := range map[string]string{
		"\ufeffpass word\r\n":            "pass word",
		" p\nw \n":                       " p\nw ",
		strings.Repeat("p", 4095) + "\n": strings.Repeat("p", 4095),
	} {
		cfg, err := provider.ClientConfigFromEnv(mapEnv(map[string]string{provider.EnvPasswordFile: passwordFile("good", content)}), "test")
		if err != nil || !reflect.DeepEqual(cfg.Password, client.NewSecret(want)) {
			t.Errorf("a password file of %d bytes: %v, or not the password it holds", len(content), err)
		}
	}

	cfg, err := provider.ClientConfigFromEnv(mapEnv(map[string]string{
		provider.EnvEndpoint: "https://nas.example.com:5001", provider.EnvUsername: "tf", provider.EnvTimeout: "90s",
		provider.EnvCAFile: "ca.pem", provider.EnvInsecureSkipVerify: "true", provider.EnvTLSSPKISHA256: "a, b",
	}), "1.2.3")
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Endpoint != "https://nas.example.com:5001" || cfg.Username != "tf" || cfg.Timeout != 90*time.Second || cfg.CAFile != "ca.pem" ||
		!cfg.InsecureSkipVerify || !slices.Equal(cfg.TLSSPKISHA256, []string{"a", "b"}) || cfg.UserAgent != "terraform-provider-synology/1.2.3" {
		t.Errorf("the configuration does not follow the environment: %+v", cfg)
	}

	if cfg, err := provider.ClientConfigFromEnv(mapEnv(nil), "test"); err != nil || cfg.Timeout != client.DefaultTimeout || cfg.InsecureSkipVerify {
		t.Errorf("an empty environment: %+v, %v", cfg, err)
	}
}
