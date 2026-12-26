package kit_test

import (
	"reflect"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

func TestMergeSettings(t *testing.T) {
	t.Parallel()

	// DSM's reply decodes numbers as float64; the configuration has int64.
	current := map[string]any{"enable": true, "port": float64(445), "workgroup": "WORKGROUP", "list": []any{"a"}}

	cases := map[string]struct {
		configured  map[string]any
		want        map[string]any
		wantChanged bool
	}{
		"nothing configured": {map[string]any{}, nil, false},
		"same values":        {map[string]any{"enable": true, "port": int64(445), "list": []string{"a"}}, nil, false},
		"changed keys only":  {map[string]any{"enable": true, "port": int64(446)}, map[string]any{"port": int64(446)}, true},
		"key DSM lacks":      {map[string]any{"new": "x"}, map[string]any{"new": "x"}, true},
		"list differs":       {map[string]any{"list": []string{"a", "b"}}, map[string]any{"list": []string{"a", "b"}}, true},
	}

	for name, tc := range cases {
		got, changed := kit.MergeSettings(current, tc.configured)
		if changed != tc.wantChanged || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: MergeSettings = %v, %v; want %v, %v", name, got, changed, tc.want, tc.wantChanged)
		}

		if show := kit.SettingsShow(current, tc.configured); show == tc.wantChanged {
			t.Errorf("%s: SettingsShow = %v", name, show)
		}
	}

	if current["port"] != float64(445) {
		t.Error("MergeSettings changed DSM's values")
	}
}
