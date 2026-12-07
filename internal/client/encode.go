package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Format is how a method expects its parameter values, as DSM advertises in
// SYNO.API.Info's requestFormat.
type Format int

const (
	// FormatJSON sends every value as JSON text: strings quoted, numbers and
	// booleans literal, lists and objects as JSON. DSM advertises "JSON".
	FormatJSON Format = iota

	// FormatRaw sends strings verbatim and integers in decimal. DSM advertises
	// no request format; SYNO.API.Auth is the main example.
	FormatRaw
)

func (f Format) String() string {
	if f == FormatRaw {
		return "raw"
	}

	return "JSON"
}

// Params are a method's parameters. Values may be string, Secret, bool, the
// integer types, json.RawMessage, or (FormatJSON only) anything encoding/json
// can marshal. A Secret must be a parameter of its own: inside a list or an
// object it fails to encode.
type Params map[string]any

// reservedParams are set by the client itself.
var reservedParams = map[string]bool{
	"api":       true,
	"version":   true,
	"method":    true,
	"_sid":      true,
	"SynoToken": true,
}

func encodeParams(f Format, p Params, form url.Values) error {
	for key, value := range p {
		if reservedParams[key] {
			return fmt.Errorf("parameter %q is set by the client", key)
		}

		encoded, err := encodeValue(f, value)
		if err != nil {
			return fmt.Errorf("parameter %q: %w", key, err)
		}

		form.Set(key, encoded)
	}

	return nil
}

func encodeValue(f Format, value any) (string, error) {
	if s, ok := value.(Secret); ok {
		value = s.reveal()
	}

	if f == FormatRaw {
		switch v := value.(type) {
		case string:
			return v, nil
		case int:
			return strconv.Itoa(v), nil
		case int64:
			return strconv.FormatInt(v, 10), nil
		default:
			return "", fmt.Errorf("a raw-format API takes strings and integers, not %T", value)
		}
	}

	if raw, ok := value.(json.RawMessage); ok {
		if !json.Valid(raw) {
			return "", fmt.Errorf("json.RawMessage is not valid JSON")
		}

		return string(raw), nil
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)

	if err := enc.Encode(value); err != nil {
		if errors.Is(err, errSecretMarshal) {
			return "", errSecretMarshal
		}

		return "", fmt.Errorf("cannot encode %T as JSON", value)
	}

	return strings.TrimSuffix(buf.String(), "\n"), nil
}
