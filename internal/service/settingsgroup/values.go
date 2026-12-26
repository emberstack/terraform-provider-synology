package settingsgroup

import "maps"

// Values holds settings by attribute name, as Go values: bool, int64,
// string, or a sorted []string or []int64 for a set. A setting DSM did not
// return is absent. It may also hold what else a write needs of the reply it
// was read from (SetSnapshot).
type Values map[string]any

// snapshotKey holds the snapshot; no attribute has an empty name.
const snapshotKey = ""

// SetSnapshot keeps read, what DSM answered, with the settings Read copied
// from it, so that Preflight and Send need no second read for what no setting
// shows. Nothing of it reaches state or a message.
func SetSnapshot(v Values, read any) {
	v[snapshotKey] = read
}

// SnapshotOf returns what SetSnapshot kept in v. It panics when that is no T,
// a mistake in the Def: a write completed from T's zero value would clear what
// DSM has.
func SnapshotOf[T any](v Values) T {
	return v[snapshotKey].(T)
}

// Merged returns current with changed in place: every setting as the write
// leaves it, for an API that takes its settings whole.
func Merged(current, changed Values) Values {
	all := maps.Clone(current)
	if all == nil {
		all = Values{}
	}

	maps.Copy(all, changed)

	return all
}

// BoolValue, IntValue and StringValue copy a field DSM returned into v.
func BoolValue(v Values, name string, p *bool) {
	if p != nil {
		v[name] = *p
	}
}

func IntValue(v Values, name string, p *int64) {
	if p != nil {
		v[name] = *p
	}
}

func StringValue(v Values, name string, p *string) {
	if p != nil {
		v[name] = *p
	}
}

// BoolOf, IntOf and StringOf return a pointer to the setting in v, or nil.
func BoolOf(v Values, name string) *bool {
	return pointerTo[bool](v, name)
}

func IntOf(v Values, name string) *int64 {
	return pointerTo[int64](v, name)
}

func StringOf(v Values, name string) *string {
	return pointerTo[string](v, name)
}

func pointerTo[T any](v Values, name string) *T {
	if value, ok := v[name].(T); ok {
		return &value
	}

	return nil
}

// IntsOf returns the IntSet setting in v, or nil when v does not hold it; an
// empty set is not nil.
func IntsOf(v Values, name string) []int64 {
	items, _ := v[name].([]int64)
	return items
}
