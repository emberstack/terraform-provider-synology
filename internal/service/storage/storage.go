// Package storage holds the storage data sources (synology_storage_volumes,
// synology_storage_volume, synology_storage_pools, synology_storage_disks),
// the maintenance schedules (synology_storage_scrubbing_schedule,
// synology_storage_space_reclamation_schedule,
// synology_storage_dedupe_schedule) and the scheduled S.M.A.R.T. tests
// (synology_storage_smart_test_task).
package storage

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmstorage "github.com/emberstack/terraform-provider-synology/internal/dsm/storage"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a
// schedule write.
const readBackBudget = 30 * time.Second

// hoursSetType is a run window's value type: the hours of one day.
var hoursSetType = types.SetType{ElemType: types.Int64Type}

// runWindowAttribute is the schema of a run window.
func runWindowAttribute(what string) schema.MapAttribute {
	return schema.MapAttribute{
		Description: what + " Keys are lowercase day names (`sunday` to `saturday`); each value is the set of hours, 0 to 23, " +
			"in DSM's time zone, an hour standing for the hour that starts then. A day left out has no hours. Every day needs at " +
			"least one hour to be listed.",
		Optional:      true,
		Computed:      true,
		ElementType:   hoursSetType,
		PlanModifiers: []planmodifier.Map{kit.KeepUnset()},
	}
}

// weekValue is a week's hours as a run window: days with at least one hour.
func weekValue(w dsmstorage.Week) (types.Map, diag.Diagnostics) {
	var diags diag.Diagnostics

	days := map[string]attr.Value{}

	for d, hours := range w {
		var on []attr.Value

		for h, set := range hours {
			if set {
				on = append(on, types.Int64Value(int64(h)))
			}
		}

		if len(on) == 0 {
			continue
		}

		v, ds := types.SetValue(types.Int64Type, on)
		diags.Append(ds...)
		days[dsmstorage.Days[d]] = v
	}

	m, ds := types.MapValue(hoursSetType, days)
	diags.Append(ds...)

	return m, diags
}

// weekFrom reads a run window, which validateWindow accepted.
func weekFrom(ctx context.Context, m types.Map) (dsmstorage.Week, diag.Diagnostics) {
	var (
		w     dsmstorage.Week
		days  map[string][]int64
		diags diag.Diagnostics
	)

	diags.Append(m.ElementsAs(ctx, &days, false)...)

	for day, hours := range days {
		d := slices.Index(dsmstorage.Days, day)
		for _, h := range hours {
			if d >= 0 && h >= 0 && h < 24 {
				w[d][h] = true
			}
		}
	}

	return w, diags
}

// validateWindow checks a configured run window: known day names, hours 0 to
// 23, and no day without hours, which DSM would read back as left out.
func validateWindow(ctx context.Context, at path.Path, m types.Map, diags *diag.Diagnostics) {
	if !kit.Known(m) {
		return
	}

	for day, v := range m.Elements() {
		if !slices.Contains(dsmstorage.Days, day) {
			diags.AddAttributeError(at.AtMapKey(day), "Unknown day",
				fmt.Sprintf("%q is not a day; use sunday, monday, tuesday, wednesday, thursday, friday or saturday.", day))

			continue
		}

		set, ok := v.(types.Set)
		if !ok || set.IsUnknown() {
			continue
		}

		if set.IsNull() || len(set.Elements()) == 0 {
			diags.AddAttributeError(at.AtMapKey(day), "Day without hours",
				"Leave a day without hours out of the map: DSM reads it back as left out.")

			continue
		}

		// An hour may be unknown until the apply.
		var hours []types.Int64
		diags.Append(set.ElementsAs(ctx, &hours, false)...)

		for _, hour := range hours {
			if h := hour.ValueInt64(); !hour.IsUnknown() && (h < 0 || h > 23) {
				diags.AddAttributeError(at.AtMapKey(day), "Hour out of range", fmt.Sprintf("Hour %d is not between 0 and 23.", h))
			}
		}
	}
}
