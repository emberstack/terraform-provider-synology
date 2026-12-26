package client

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

var unsafeFileChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)

// shapeMu serializes the recorder's read, merge and write of a file: every
// client in the process may record into the same directory.
var shapeMu sync.Mutex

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
// For a download it adds the two headers the client decides by, and when the
// body is a file, that it had a length, never its content.
//
// A recording that cannot be written does not fail the call: the first one is
// logged.
func (c *Client) recordShape(ctx context.Context, ex exchange, resp *http.Response, body []byte) {
	if c.shapeDir == "" {
		return
	}

	m, status := ex.m, resp.StatusCode

	keys := slices.Clone(ex.keys)
	slices.Sort(keys)
	keys = slices.Compact(keys)

	doc := map[string]any{
		"api":          m.API,
		"method":       m.Name,
		"version":      ex.version,
		"http_status":  status,
		"request_keys": keys,
	}

	outcome := fmt.Sprintf("http-%d", status)

	var reply downloadReply
	if ex.download {
		reply = newDownloadReply(resp)
		doc["response_headers"] = map[string]any{"content_type": reply.mediaType, "content_disposition": reply.attachment}
	}

	var parsed any
	if reply.isFile {
		doc["response"] = map[string]any{"file_bytes": "number"}
		outcome = "file"
	} else if err := json.Unmarshal(body, &parsed); err == nil {
		shape := shapeOf(parsed)
		if top, ok := shape.(map[string]any); ok && top["data"] != nil {
			for _, p := range m.KeyedShapes {
				top["data"] = collapseKeys(top["data"], p)
			}
		}

		doc["response"] = shape

		var env envelope
		if json.Unmarshal(body, &env) == nil && env.Success != nil && isSuccess(resp) {
			switch {
			case *env.Success:
				outcome = "ok"
			case env.Error != nil:
				outcome = fmt.Sprintf("err-%d", env.Error.Code)
				doc["error_code"] = env.Error.Code
			default:
				outcome = "err"
			}
		}
	} else {
		doc["response"] = map[string]any{"non_json_bytes": "number"}
	}

	name := unsafeFileChars.ReplaceAllString(fmt.Sprintf("%s.%s.v%d.%s.json", m.API, m.Name, ex.version, outcome), "_")

	if err := writeShape(c.shapeDir, name, doc); err != nil && c.log != nil {
		c.shapeFailure.Do(func() {
			c.log(ctx, "cannot record DSM reply shapes", map[string]any{"directory": c.shapeDir, "error": err.Error()})
		})
	}
}

// writeShape writes doc to the file name in dir, merged into an earlier
// recording of the same outcome. The file is replaced in one step: another
// process may be reading it.
func writeShape(dir, name string, doc map[string]any) error {
	shapeMu.Lock()
	defer shapeMu.Unlock()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}

	raw, err := encodeShape(doc)
	if err != nil {
		return err
	}

	file := filepath.Join(dir, name)

	if existing, err := os.ReadFile(file); err == nil { //nolint:gosec // A file the recorder named, in the directory SYNOLOGY_RECORD_SHAPES names.
		if merged, err := MergeRecordings(existing, raw); err == nil {
			raw = merged
		}
	}

	temp, err := os.CreateTemp(dir, name+".*.tmp")
	if err != nil {
		return err
	}

	_, err = temp.Write(raw)
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}

	if err == nil {
		err = os.Rename(temp.Name(), file)
	}

	if err != nil {
		_ = os.Remove(temp.Name())
	}

	return err
}

// MergeRecordings returns the recording next with what earlier, a recording of
// the same outcome, shows besides: request keys, and keys and types of the
// reply. So a later call with a smaller reply (an empty errors array, say) does
// not hide what an earlier one showed.
func MergeRecordings(earlier, next []byte) ([]byte, error) {
	var previous struct {
		RequestKeys []string `json:"request_keys"`
		Response    any      `json:"response"`
	}
	if err := json.Unmarshal(earlier, &previous); err != nil {
		return nil, err
	}

	var keys struct {
		RequestKeys []string `json:"request_keys"`
	}
	if err := json.Unmarshal(next, &keys); err != nil {
		return nil, err
	}

	var doc map[string]any
	if err := json.Unmarshal(next, &doc); err != nil {
		return nil, err
	}

	all := slices.Concat(keys.RequestKeys, previous.RequestKeys)
	slices.Sort(all)
	doc["request_keys"] = slices.Compact(all)

	if previous.Response != nil {
		doc["response"] = mergeShapes(previous.Response, doc["response"])
	}

	return encodeShape(doc)
}

func encodeShape(doc map[string]any) ([]byte, error) {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}

	return append(raw, '\n'), nil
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

// NullableKey marks, beside an object's own keys, that DSM also answered null
// in its place. No DSM reply has a key of this name.
const NullableKey = "?"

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
				if key == NullableKey {
					continue
				}

				if merged == nil {
					merged = x[key]
					continue
				}

				merged = mergeShapes(merged, x[key])
			}

			out := map[string]any{}
			if merged != nil {
				out["*"] = merged
			}

			if null, ok := x[NullableKey]; ok {
				out[NullableKey] = null
			}

			return out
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

// mergeShapes unions two shapes: object keys from both, an object that is null
// elsewhere marked with NullableKey, and differing scalar types joined as
// "number|string". Any other mix is "mixed".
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

	if aIsMap && b == "null" {
		return nullable(aMap)
	}

	if bIsMap && a == "null" {
		return nullable(bMap)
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

// nullable is the object shape with NullableKey set.
func nullable(shape map[string]any) map[string]any {
	out := maps.Clone(shape)
	out[NullableKey] = "null"

	return out
}
