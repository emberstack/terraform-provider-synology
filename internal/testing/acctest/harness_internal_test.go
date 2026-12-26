package acctest

import (
	"slices"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

func TestWithoutProviderEnv(t *testing.T) {
	t.Parallel()

	got := withoutProviderEnv([]string{"PATH=/bin", "SYNOLOGY_ENDPOINT=https://dsm.test", "synology_password_file=x", "TF_ACC=1", "TF_LOG=debug", "=C:=C:\\"})
	if want := []string{"PATH=/bin", "TF_LOG=debug", "=C:=C:\\"}; !slices.Equal(got, want) {
		t.Errorf("kept %v, want %v", got, want)
	}
}

func TestCheckGone(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.Groups = append(f.Groups, map[string]any{"name": "tfacc-left", "gid": 1000, "description": ""})

	c, _ := dsmtest.FakeClient(t, f)

	if err := CheckGone(c, Groups, "tfacc-gone")(nil); err != nil {
		t.Errorf("an object DSM does not have: %v", err)
	}

	if err := CheckGone(c, Groups, "tfacc-gone", "tfacc-left")(nil); err == nil || !strings.Contains(err.Error(), "tfacc-left") {
		t.Errorf("an object DSM still has: %v", err)
	}

	f.FailOnce("SYNO.Core.Group.list", 105)
	f.FailOnce("SYNO.Core.Group.get", 105)

	if err := CheckGone(c, Groups, "tfacc-gone")(nil); err == nil {
		t.Error("a failed read passed for an object that is gone")
	}
}
