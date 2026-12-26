package dsmtest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// longID matches a UUID, or a run of hex digits long enough to be an id or a
// digest: an object DSM keys by id, which needs an entry in its method's
// KeyedShapes.
var longID = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}|[0-9a-f]{16,}`)

// RecordingProblems lists what keeps the recording raw from being pinned, and
// so published: a value where the recorder writes only the names of types, and
// a key that names an object, an address or an id rather than a field. names
// are further keys to refuse, compared without case, such as the account the
// recording run signed in with.
//
// A shared folder called media passes: read the keys a pin adds.
func RecordingProblems(raw []byte, names ...string) []string {
	var r recording
	if err := json.Unmarshal(raw, &r); err != nil {
		return []string{"not a recording: " + err.Error()}
	}

	var problems []string

	walk(r.Response, "response", func(at, key string) {
		if why := keyProblem(key, names); why != "" {
			problems = append(problems, fmt.Sprintf("key %q in %s %s", key, at, why))
		}
	}, func(at string, leaf any) {
		if !isTypeName(leaf) {
			problems = append(problems, at+" holds a value, not the name of a type")
		}
	})

	for _, key := range r.RequestKeys {
		if why := keyProblem(key, names); why != "" {
			problems = append(problems, fmt.Sprintf("request key %q %s", key, why))
		}
	}

	return problems
}

// ResponseKeys returns the path of every key in the recording raw's reply.
func ResponseKeys(raw []byte) (map[string]bool, error) {
	var r recording
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, err
	}

	keys := map[string]bool{}
	walk(r.Response, "response", func(at, key string) { keys[at+"."+key] = true }, func(string, any) {})

	return keys, nil
}

// walk calls key for every object key in shape, and leaf for everything that is
// neither an object nor a list, with the path that leads there.
func walk(shape any, at string, key func(at, key string), leaf func(at string, v any)) {
	switch x := shape.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(x)) {
			key(at, k)
			walk(x[k], at+"."+k, key, leaf)
		}
	case []any:
		for _, item := range x {
			walk(item, at+"[]", key, leaf)
		}
	default:
		leaf(at, x)
	}
}

func isTypeName(leaf any) bool {
	text, ok := leaf.(string)
	if !ok {
		return false
	}

	for _, name := range strings.Split(text, "|") {
		if !slices.Contains([]string{"bool", "number", "string", "null", "mixed"}, name) {
			return false
		}
	}

	return true
}

func keyProblem(key string, names []string) string {
	_, notAddress := netip.ParseAddr(key)

	switch {
	case slices.ContainsFunc(names, func(name string) bool { return name != "" && strings.EqualFold(name, key) }):
		return "is a name of the recording run"
	case strings.Contains(strings.ToLower(key), Prefix):
		return "names an object of the acceptance tests"
	case notAddress == nil:
		return "is an address"
	case longID.MatchString(key):
		return "holds an id"
	case strings.ContainsAny(key, "/@"):
		return "looks like a path or an account"
	// Docker labels are fields whose names have dots.
	case strings.Contains(key, ".") && !strings.HasPrefix(key, "com.docker.compose."):
		return "looks like a host or file name"
	}

	return ""
}
