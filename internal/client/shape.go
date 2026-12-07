package client

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// downloadShape is what a download recording keeps besides the request keys:
// the reply's media type, whether it named an attachment, and whether the
// client took the body for file content.
type downloadShape struct {
	mediaType   string
	disposition bool
	file        bool
}

// recordShape writes the structure of one exchange to ShapeDir: the request's
// parameter names and the response with every value replaced by its JSON type.
// The only values kept are the HTTP status, DSM's numeric error code and, for a
// download, the reply's media type and whether it named an attachment. No
// credential, name or address is written. Object keys are kept, and a few DSM
// replies use names as keys, so review recordings before sharing them.
//
// Files are named <api>.<method>.v<version>.<outcome>.json, where outcome is
// ok, err-<code> (err without a code), file for a downloaded file, or
// http-<status> for anything else, so a failed call never overwrites the
// recording of a successful one.
//
// dl is set for downloads: it adds the two headers the client decides by, and
// when the body is a file, records its length only, never its content. keyed
// are the method's KeyedShapes.
func (c *Client) recordShape(api, method string, version int, status int, requestKeys []string, body []byte, dl *downloadShape, keyed []string) {
	if c.shapeDir == "" {
		return
	}

	keys := slices.Clone(requestKeys)
	slices.Sort(keys)
	keys = slices.Compact(keys)

	doc := map[string]any{
		"api":          api,
		"method":       method,
		"version":      version,
		"http_status":  status,
		"request_keys": keys,
	}

	outcome := fmt.Sprintf("http-%d", status)

	if dl != nil {
		doc["response_headers"] = map[string]any{"content_type": dl.mediaType, "content_disposition": dl.disposition}
	}

	var parsed any
	if dl != nil && dl.file {
		doc["response"] = map[string]any{"file_bytes": "number"}
		outcome = "file"
	} else if err := json.Unmarshal(body, &parsed); err == nil {
		shape := shapeOf(parsed)
		if top, ok := shape.(map[string]any); ok && top["data"] != nil {
			for _, p := range keyed {
				top["data"] = collapseKeys(top["data"], p)
			}
		}

		doc["response"] = shape

		var env envelope
		if json.Unmarshal(body, &env) == nil && env.Success != nil && status >= 200 && status <= 299 {
			if *env.Success {
				outcome = "ok"
			} else if env.Error != nil {
				outcome = fmt.Sprintf("err-%d", env.Error.Code)
				doc["error_code"] = env.Error.Code
			} else {
				outcome = "err"
			}
		}
	} else {
		doc["response"] = map[string]any{"non_json_bytes": "number"}
	}

	if err := os.MkdirAll(c.shapeDir, 0o700); err != nil {
		return
	}

	name := unsafeFileChars.ReplaceAllString(fmt.Sprintf("%s.%s.v%d.%s.json", api, method, version, outcome), "_")
	file := filepath.Join(c.shapeDir, name)

	c.shapeMu.Lock()
	defer c.shapeMu.Unlock()

	// Merge into an earlier recording of the same outcome, so a later call
	// with a smaller reply (an empty errors array, say) does not hide what an
	// earlier one showed.
	if existing, err := os.ReadFile(file); err == nil { //nolint:gosec // A file the recorder named, in the directory SYNOLOGY_RECORD_SHAPES names.
		var previous map[string]any
		if json.Unmarshal(existing, &previous) == nil {
			if prevResponse, ok := previous["response"]; ok {
				doc["response"] = mergeShapes(prevResponse, doc["response"])
			}

			if prevKeys, ok := previous["request_keys"].([]any); ok {
				for _, k := range prevKeys {
					if s, ok := k.(string); ok && !slices.Contains(keys, s) {
						keys = append(keys, s)
					}
				}
				slices.Sort(keys)
				doc["request_keys"] = keys
			}
		}
	}

	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return
	}

	_ = os.WriteFile(file, append(raw, '\n'), 0o600)
}

// shapeOf replaces every scalar in v with its JSON type name. An array becomes
// one element: the merge of all its elements' shapes, so a key present in only
// some items still shows.
func shapeOf(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for key, value := range x {
			out[key] = shapeOf(value)
		}

		return out
	case []any:
		if len(x) == 0 {
			return []any{}
		}

		merged := shapeOf(x[0])
		for _, item := range x[1:] {
			merged = mergeShapes(merged, shapeOf(item))
		}

		return []any{merged}
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "bool"
	default:
		return "null"
	}
}

// collapseKeys replaces the object at dotted path p inside shape with one key,
// "*", holding the merge of its values. Arrays on the way are passed through;
// a path that does not lead to an object leaves shape as it is.
func collapseKeys(shape any, p string) any {
	switch x := shape.(type) {
	case []any:
		if len(x) == 1 {
			return []any{collapseKeys(x[0], p)}
		}

		return x
	case map[string]any:
		if p == "" {
			if len(x) == 0 {
				return x
			}

			var merged any
			for _, key := range slices.Sorted(maps.Keys(x)) {
				if merged == nil {
					merged = x[key]
					continue
				}

				merged = mergeShapes(merged, x[key])
			}

			return map[string]any{"*": merged}
		}

		head, rest, _ := strings.Cut(p, ".")
		if v, ok := x[head]; ok {
			x[head] = collapseKeys(v, rest)
		}

		return x
	default:
		return shape
	}
}

// mergeShapes unions two shapes: object keys from both, and differing scalar
// types joined as "number|string".
func mergeShapes(a, b any) any {
	aMap, aIsMap := a.(map[string]any)
	bMap, bIsMap := b.(map[string]any)

	if aIsMap && bIsMap {
		out := make(map[string]any, len(aMap)+len(bMap))
		for key, value := range aMap {
			out[key] = value
		}

		for key, value := range bMap {
			if existing, ok := out[key]; ok {
				out[key] = mergeShapes(existing, value)
			} else {
				out[key] = value
			}
		}

		return out
	}

	aList, aIsList := a.([]any)
	bList, bIsList := b.([]any)

	if aIsList && bIsList {
		switch {
		case len(aList) == 0:
			return bList
		case len(bList) == 0:
			return aList
		default:
			return []any{mergeShapes(aList[0], bList[0])}
		}
	}

	aText, aIsText := a.(string)
	bText, bIsText := b.(string)

	if aIsText && bIsText {
		types := map[string]bool{}
		for _, t := range strings.Split(aText+"|"+bText, "|") {
			types[t] = true
		}

		names := make([]string, 0, len(types))
		for t := range types {
			names = append(names, t)
		}
		slices.Sort(names)

		return strings.Join(names, "|")
	}

	return "mixed"
}
