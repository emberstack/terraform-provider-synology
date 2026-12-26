// Package dsm holds what the API family packages share: lenient reading of
// DSM's reply objects, checked reading of its list replies, and write
// serialisation, within one provider process (Serialize) and across those of
// one user (SerializeAcross).
//
// Each family package under dsm/ declares the methods it calls (methods.go),
// its model and reads (<family>.go) and its writes (write.go). Families know
// DSM's wire format and nothing about Terraform.
package dsm

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// Object is one JSON object from a DSM reply. Its accessors read a field
// leniently: absent, null or of an unexpected type reads as nil, so a field
// the provider only reports never fails a whole call. A family that binds
// state to a field (a gid, uid or uuid) checks that it is there.
type Object map[string]json.RawMessage

func (o Object) field(key string) (json.RawMessage, bool) {
	raw, ok := o[key]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, false
	}

	return raw, true
}

// String returns the field as a string, or nil.
func (o Object) String(key string) *string {
	raw, ok := o.field(key)
	if !ok {
		return nil
	}

	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return nil
	}

	return &s
}

// Bool returns the field as a bool, or nil. It accepts true/false, 0/1 and
// the strings "true", "false", "yes", "no".
func (o Object) Bool(key string) *bool {
	raw, ok := o.field(key)
	if !ok {
		return nil
	}

	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return &b
	}

	var n float64
	if err := json.Unmarshal(raw, &n); err == nil && (n == 0 || n == 1) {
		v := n == 1
		return &v
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		switch strings.ToLower(s) {
		case "true", "yes":
			v := true
			return &v
		case "false", "no":
			v := false
			return &v
		}
	}

	return nil
}

// Int returns the field as an integer, or nil. It accepts a JSON integer or a
// string holding one.
func (o Object) Int(key string) *int64 {
	raw, ok := o.field(key)
	if !ok {
		return nil
	}

	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		if v, err := n.Int64(); err == nil {
			return &v
		}
	}

	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if v, err := strconv.ParseInt(s, 10, 64); err == nil {
			return &v
		}
	}

	return nil
}

// Float returns the field as a number, or nil.
func (o Object) Float(key string) *float64 {
	raw, ok := o.field(key)
	if !ok {
		return nil
	}

	var f float64
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}

	return &f
}

// DecodeList reads a list reply of method m: the array under key, which must
// hold as many items as the reply's total. A list the provider decides absence
// from is only trusted when it is complete.
func DecodeList(m client.Method, data json.RawMessage, key string) ([]Object, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
	}

	var top Object
	if err := json.Unmarshal(data, &top); err != nil {
		return nil, unexpected("the reply is not an object")
	}

	raw, ok := top.field(key)
	if !ok {
		return nil, unexpected("the reply has no " + key + " array")
	}

	var items []Object
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, unexpected("the reply's " + key + " is not an array of objects")
	}

	if total := top.Int("total"); total == nil || *total != int64(len(items)) {
		return nil, unexpected("the " + key + " list is incomplete: its total differs from the items returned")
	}

	return items, nil
}

// DecodeArray reads a reply of method m whose data is a bare JSON array of
// objects, without a total. Absent or null data is an error, not an empty
// list: the provider decides absence only from a list DSM returned.
func DecodeArray(m client.Method, data json.RawMessage) ([]Object, error) {
	if len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply has no list"}
	}

	var items []Object
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply is not an array of objects"}
	}

	for _, item := range items {
		if item == nil {
			return nil, &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: "the reply's list holds an item that is not an object"}
		}
	}

	return items, nil
}

// DecodeKeyed reads a reply of method m whose data is an object keyed by id:
// every value must be an object whose idKey field, a string or an integer in
// decimal, equals its key. Absent or null data is an error, not an empty set.
func DecodeKeyed(m client.Method, data json.RawMessage, idKey string) (map[string]Object, error) {
	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: m.API, Method: m.Name, What: what}
	}

	if len(bytes.TrimSpace(data)) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, unexpected("the reply has no objects")
	}

	var items map[string]Object
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, unexpected("the reply is not an object of objects")
	}

	for key, item := range items {
		if item == nil {
			return nil, unexpected("the reply holds a value that is not an object")
		}

		id := item.String(idKey)
		if n := item.Int(idKey); id == nil && n != nil {
			decimal := strconv.FormatInt(*n, 10)
			id = &decimal
		}

		if id == nil || *id != key {
			return nil, unexpected("an object is listed under another " + idKey)
		}
	}

	return items, nil
}
