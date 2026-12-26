package dsm_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

var listMethod = client.Method{API: "SYNO.Test", Name: "list"}

func unexpected(err error) bool {
	var u *client.UnexpectedReplyError
	return errors.As(err, &u)
}

// The accessors read a field of an unexpected type as absent.
func TestObjectAccessors(t *testing.T) {
	t.Parallel()

	var o dsm.Object
	if err := json.Unmarshal([]byte(`{"text":"a","empty":"","yes":"Yes","no":"false","one":1,"zero":0,"two":2,"on":true,
		"digits":"42","half":1.5,"big":9007199254740993,"null":null,"list":[1],"object":{}}`), &o); err != nil {
		t.Fatal(err)
	}

	// show renders what a pointer holds, or "-" for nil.
	show := func(v any) string {
		if rv := reflect.ValueOf(v); !rv.IsNil() {
			return fmt.Sprint(rv.Elem().Interface())
		}

		return "-"
	}

	for key, want := range map[string]struct{ text, flag, number string }{
		"text":   {"a", "-", "-"},
		"empty":  {"", "-", "-"},
		"yes":    {"Yes", "true", "-"},
		"no":     {"false", "false", "-"},
		"one":    {"-", "true", "1"},
		"zero":   {"-", "false", "0"},
		"two":    {"-", "-", "2"},
		"on":     {"-", "true", "-"},
		"digits": {"42", "-", "42"},
		"half":   {"-", "-", "-"},
		"big":    {"-", "-", "9007199254740993"},
		"null":   {"-", "-", "-"},
		"list":   {"-", "-", "-"},
		"object": {"-", "-", "-"},
		"absent": {"-", "-", "-"},
	} {
		if text, flag, number := show(o.String(key)), show(o.Bool(key)), show(o.Int(key)); text != want.text || flag != want.flag || number != want.number {
			t.Errorf("%s reads as %q, %s and %s; want %q, %s and %s", key, text, flag, number, want.text, want.flag, want.number)
		}
	}
}

func TestDecodeList(t *testing.T) {
	t.Parallel()

	for _, good := range []string{`{"items":[{"name":"a"},{"name":"b"}],"total":2}`, `{"items":[{"name":"a"},{"name":"b"}],"total":"2"}`} {
		items, err := dsm.DecodeList(listMethod, json.RawMessage(good), "items")
		if err != nil || len(items) != 2 || *items[1].String("name") != "b" {
			t.Errorf("DecodeList(%s) = %v, %v", good, items, err)
		}
	}

	if items, err := dsm.DecodeList(listMethod, json.RawMessage(`{"items":[],"total":0}`), "items"); err != nil || len(items) != 0 {
		t.Errorf("an empty list: %v, %v", items, err)
	}

	for _, bad := range []string{
		``, `null`, `[]`, `{"total":0}`, `{"items":null,"total":0}`, `{"items":{},"total":0}`, `{"items":["a"],"total":1}`,
		`{"items":[]}`, `{"items":[],"total":1}`, `{"items":[{"name":"a"}],"total":2}`, `{"items":[{"name":"a"}],"total":0}`,
	} {
		if _, err := dsm.DecodeList(listMethod, json.RawMessage(bad), "items"); !unexpected(err) {
			t.Errorf("DecodeList(%q) = %v, want an UnexpectedReplyError", bad, err)
		}
	}
}

func TestDecodeArray(t *testing.T) {
	t.Parallel()

	items, err := dsm.DecodeArray(listMethod, json.RawMessage(`[{"task_name":"a"},{"task_name":"b"}]`))
	if err != nil || len(items) != 2 || *items[1].String("task_name") != "b" {
		t.Fatalf("DecodeArray = %v, %v", items, err)
	}

	if items, err := dsm.DecodeArray(listMethod, json.RawMessage(`[]`)); err != nil || len(items) != 0 {
		t.Errorf("an empty array: %v, %v", items, err)
	}

	for _, bad := range []string{``, `null`, ` null `, `{}`, `{"items":[]}`, `[1]`, `[null]`, `["a"]`, `[{"a":1},2]`} {
		if _, err := dsm.DecodeArray(listMethod, json.RawMessage(bad)); !unexpected(err) {
			t.Errorf("DecodeArray(%q) = %v, want an UnexpectedReplyError", bad, err)
		}
	}
}

func TestDecodeKeyed(t *testing.T) {
	t.Parallel()

	items, err := dsm.DecodeKeyed(listMethod, json.RawMessage(`{"x1":{"id":"x1","name":"a"},"x2":{"id":"x2"}}`), "id")
	if err != nil || len(items) != 2 || *items["x1"].String("name") != "a" {
		t.Fatalf("DecodeKeyed = %v, %v", items, err)
	}

	if items, err := dsm.DecodeKeyed(listMethod, json.RawMessage(`{"7":{"id":7}}`), "id"); err != nil || len(items) != 1 {
		t.Errorf("numeric ids: %v, %v", items, err)
	}

	if items, err := dsm.DecodeKeyed(listMethod, json.RawMessage(`{}`), "id"); err != nil || len(items) != 0 {
		t.Errorf("an empty object: %v, %v", items, err)
	}

	for _, bad := range []string{
		``, `null`, `[]`, `{"x1":null}`, `{"x1":1}`,
		`{"x1":{"id":"x2"}}`, `{"x1":{"name":"a"}}`, `{"1":{"id":2}}`, `{"1":{"id":1.5}}`,
	} {
		if _, err := dsm.DecodeKeyed(listMethod, json.RawMessage(bad), "id"); !unexpected(err) {
			t.Errorf("DecodeKeyed(%q) = %v, want an UnexpectedReplyError", bad, err)
		}
	}
}

// Serialize lets one holder of a key in at a time, per client; other keys and
// other clients are not held up.
func TestSerialize(t *testing.T) {
	t.Parallel()

	a, err := client.New(client.Config{Endpoint: "https://dsm.test:5001"})
	if err != nil {
		t.Fatal(err)
	}

	b, err := client.New(client.Config{Endpoint: "https://dsm.test:5001"})
	if err != nil {
		t.Fatal(err)
	}

	var inside, most atomic.Int32
	var wg sync.WaitGroup

	for range 8 {
		wg.Go(func() {
			defer dsm.Serialize(a, "nfs")()

			n := inside.Add(1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}

			time.Sleep(2 * time.Millisecond)
			inside.Add(-1)
		})
	}

	wg.Wait()

	if most.Load() != 1 {
		t.Errorf("%d holders of one key at once", most.Load())
	}

	unlock := dsm.Serialize(a, "nfs")
	defer unlock()

	done := make(chan struct{})
	go func() {
		dsm.Serialize(a, "smb")()
		dsm.Serialize(b, "nfs")()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("another key or another client waited for a held lock")
	}
}
