// Package universalsearch holds synology_universal_search and
// synology_universal_search_folder: the Universal Search package's settings
// and indexed folders.
package universalsearch

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmuniversalsearch "github.com/emberstack/terraform-provider-synology/internal/dsm/universalsearch"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
	"github.com/emberstack/terraform-provider-synology/internal/service/settingsgroup"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write.
const readBackBudget = 30 * time.Second

// Family registers this package's resources with the provider.
var Family = kit.Family{
	Resources: []func() resource.Resource{
		NewUniversalSearchResource,
		NewUniversalSearchFolderResource,
	},
}

// NewUniversalSearchResource returns the synology_universal_search resource.
func NewUniversalSearchResource() resource.Resource {
	return settingsgroup.New(settingsgroup.Def{
		TypeName: "universal_search",
		Group:    "universal_search",
		Kind:     "Universal Search settings",
		Description: "The Universal Search package's search settings (Universal Search > Settings). " +
			"It needs the Universal Search package; without it, every operation fails.",
		Settings: []settingsgroup.Setting{
			{Name: "keyword_filter", Kind: settingsgroup.Bool, Description: "Whether searches skip common words."},
			{Name: "preload_indices", Kind: settingsgroup.Bool, Description: "Whether DSM keeps the indexes in memory for faster searches."},
			{Name: "chinese_dictionary", Kind: settingsgroup.Bool, Description: "Whether Universal Search splits Chinese text into words with a dictionary."},
			{Name: "vmtouch_enabled", Kind: settingsgroup.Bool, Description: "Whether DSM locks the indexes' files in memory."},
			{Name: "vmtouch_reserve_memory", Kind: settingsgroup.Int, Description: "The memory DSM keeps free when it locks indexes in memory, as Universal Search counts it (30 by default)."},
		},
		Read: func(ctx context.Context, c *client.Client) (settingsgroup.Values, error) {
			s, err := dsmuniversalsearch.GetSettings(ctx, c)
			if err != nil {
				return nil, err
			}

			v := settingsgroup.Values{}
			settingsgroup.SetSnapshot(v, s)
			settingsgroup.BoolValue(v, "keyword_filter", s.KeywordFilter)
			settingsgroup.BoolValue(v, "preload_indices", s.PreloadIndices)
			settingsgroup.BoolValue(v, "chinese_dictionary", s.ChineseDictionary)
			settingsgroup.BoolValue(v, "vmtouch_enabled", s.Vmtouch)
			settingsgroup.IntValue(v, "vmtouch_reserve_memory", s.VmtouchReserve)

			return v, nil
		},
		// DSM takes the settings as one object, with one no attribute shows.
		Send: func(ctx context.Context, c *client.Client, current, changed settingsgroup.Values, _ map[string]string) error {
			all := settingsgroup.Merged(current, changed)

			return dsmuniversalsearch.SetSettings(ctx, c, dsmuniversalsearch.Settings{
				KeywordFilter:     settingsgroup.BoolOf(all, "keyword_filter"),
				PreloadIndices:    settingsgroup.BoolOf(all, "preload_indices"),
				ChineseDictionary: settingsgroup.BoolOf(all, "chinese_dictionary"),
				Vmtouch:           settingsgroup.BoolOf(all, "vmtouch_enabled"),
				VmtouchReserve:    settingsgroup.IntOf(all, "vmtouch_reserve_memory"),
				VmtouchOption:     settingsgroup.SnapshotOf[dsmuniversalsearch.Settings](current).VmtouchOption,
			})
		},
		Validate: func(want settingsgroup.Values, diags *diag.Diagnostics) {
			if n := settingsgroup.IntOf(want, "vmtouch_reserve_memory"); n != nil && *n < 0 {
				diags.AddAttributeError(path.Root("vmtouch_reserve_memory"), "Invalid value", "vmtouch_reserve_memory must not be negative.")
			}
		},
	})
}
