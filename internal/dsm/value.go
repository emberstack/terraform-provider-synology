package dsm

import (
	"slices"
	"strconv"
	"strings"
)

// Deref returns what p points at, or the zero value when DSM left it out.
func Deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}

	return *p
}

// IsTrue reports a flag DSM returned as true.
func IsTrue(p *bool) bool { return p != nil && *p }

// ParseDays reads the days of a DSM schedule, 0 for Sunday to 6 joined with
// commas, sorted and without repeats; false when s holds anything else.
func ParseDays(s string) ([]int64, bool) {
	days := []int64{}

	if strings.TrimSpace(s) == "" {
		return days, true
	}

	for part := range strings.SplitSeq(s, ",") {
		day, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || day < 0 || day > 6 {
			return nil, false
		}

		days = append(days, day)
	}

	slices.Sort(days)

	return slices.Compact(days), true
}

// FormatDays writes days as ParseDays reads them.
func FormatDays(days []int64) string {
	sorted := slices.Clone(days)
	slices.Sort(sorted)

	parts := make([]string, 0, len(sorted))
	for _, day := range slices.Compact(sorted) {
		parts = append(parts, strconv.FormatInt(day, 10))
	}

	return strings.Join(parts, ",")
}
