package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const guardAPI = "SYNO.Test.Guard"

// guardFake serves guardAPI, whose every method answers success, so a write
// the guard admits succeeds and one it refuses never arrives.
func guardFake(t *testing.T) *dsmfake.Fake {
	t.Helper()

	f := dsmfake.New(t)
	f.AddAPI(guardAPI, dsmfake.API{Path: "entry.cgi", MinVersion: 1, MaxVersion: 1, RequestFormat: "JSON"},
		func(*dsmfake.Fake, dsmfake.Request) (any, int) { return nil, 0 })

	return f
}

func guardMethod(settings bool, checks ...client.Check) client.Method {
	return client.Method{API: guardAPI, Name: "write", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: settings, Checks: checks}
}

type guardCase struct {
	m     client.Method
	p     client.Params
	admit bool
}

// runGuardCases sends every case and checks the guard admitted or refused it,
// and that refused writes never reached DSM.
func runGuardCases(t *testing.T, f *dsmfake.Fake, c *client.Client, cases map[string]guardCase) {
	t.Helper()

	ctx := context.Background()
	admitted := 0

	for label, tc := range cases {
		err := c.Call(ctx, tc.m, tc.p, nil)

		switch {
		case tc.admit && err != nil:
			t.Errorf("%s: refused: %v", label, err)
		case tc.admit:
			admitted++
		case !refusedByGuard(err):
			t.Errorf("%s: not refused by the guard: %v", label, err)
		}
	}

	if n := f.Calls(guardAPI + ".write"); n != admitted {
		t.Errorf("%d writes reached DSM, want the %d admitted ones", n, admitted)
	}
}

type named struct {
	Name string `json:"name"`
}

func TestWriteGuardSelectors(t *testing.T) {
	t.Parallel()

	f := guardFake(t)
	c := guardedClient(t, f)

	name := func(at string) client.Method {
		return guardMethod(false, client.Check{Param: "p", At: at, Is: client.IsName})
	}

	obj := func(kv ...any) map[string]any {
		m := map[string]any{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i].(string)] = kv[i+1]
		}

		return m
	}

	runGuardCases(t, f, c, map[string]guardCase{
		"string":                     {name(""), client.Params{"p": "tfacc-a"}, true},
		"string outside":             {name(""), client.Params{"p": "production"}, false},
		"list of names":              {name("[]"), client.Params{"p": []string{"tfacc-a", "tfacc-b"}}, true},
		"list with one outside":      {name("[]"), client.Params{"p": []string{"tfacc-a", "production"}}, false},
		"empty list":                 {name("[]"), client.Params{"p": []string{}}, false},
		"list where a name is due":   {name(""), client.Params{"p": []string{"tfacc-a"}}, false},
		"object key":                 {name("entry.description"), client.Params{"p": obj("entry", obj("description", "tfacc-a"))}, true},
		"object key outside":         {name("entry.description"), client.Params{"p": obj("entry", obj("description", "production"))}, false},
		"object key missing":         {name("entry.description"), client.Params{"p": obj("entry", obj("name", "tfacc-a"))}, false},
		"object where a list is due": {name("[].name"), client.Params{"p": obj("name", "tfacc-a")}, false},
		"list of objects":            {name("[].name"), client.Params{"p": []any{obj("name", "tfacc-a"), obj("name", "tfacc-b")}}, true},
		"list of objects, one out":   {name("[].name"), client.Params{"p": []any{obj("name", "tfacc-a"), obj("name", "production")}}, false},
		"item without the key":       {name("[].name"), client.Params{"p": []any{obj("name", "tfacc-a"), obj("id", 1)}}, false},
		"nested lists":               {name("rules[].paths[]"), client.Params{"p": obj("rules", []any{obj("paths", []string{"tfacc-a", "tfacc-b"})})}, true},
		"nested list, one out":       {name("rules[].paths[]"), client.Params{"p": obj("rules", []any{obj("paths", []string{"tfacc-a", "x"})})}, false},
		"struct the family marshals": {name("[].name"), client.Params{"p": []named{{"tfacc-a"}}}, true},
		"raw JSON":                   {name("[].name"), client.Params{"p": json.RawMessage(`[{"name":"tfacc-a"}]`)}, true},
		"null":                       {name(""), client.Params{"p": json.RawMessage(`null`)}, false},
		"null in an item":            {name("[].name"), client.Params{"p": json.RawMessage(`[{"name":null}]`)}, false},
		"boolean":                    {name(""), client.Params{"p": true}, false},
		"object as a name":           {name(""), client.Params{"p": obj("name", "tfacc-a")}, false},
		"number as a name":           {name(""), client.Params{"p": 12}, false},
		"parameter missing":          {name(""), client.Params{"q": "tfacc-a"}, false},
		"secret is unread":           {name(""), client.Params{"p": client.NewSecret("tfacc-a")}, false},
		"prefix inside the name":     {name(""), client.Params{"p": "x-tfacc-a"}, false},
	})
}

func TestWriteGuardKinds(t *testing.T) {
	t.Parallel()

	f := guardFake(t)
	c := newClient(t, client.Config{
		Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
		WritePrefix: "tfacc-",
		WriteAllow:  map[string][]string{"image": {"busybox", "alpine:3.20"}, "package": {"PDFViewer"}},
	})

	c.SeeID(guardAPI, "42", "tfacc-a")
	c.SeeID(guardAPI, "43", "production")
	c.SeeID("SYNO.Test.Other", "44", "tfacc-b")
	c.SeeID(guardAPI, "uuid-1", "tfacc-c")
	c.SeeID(guardAPI, "1000000", "tfacc-d")

	check := func(k client.CheckKind, depth int) client.Method {
		return guardMethod(false, client.Check{Param: "p", Is: k, Depth: depth})
	}
	seen := func(scope string) client.Method {
		return guardMethod(false, client.Check{Param: "p", At: "[].id", Is: client.IsSeenID, Scope: scope})
	}
	id := guardMethod(false, client.Check{Param: "p", Is: client.IsSeenID})
	allowed := func(class string) client.Method {
		return guardMethod(false, client.Check{Param: "p", Is: client.IsAllowed, Class: class})
	}
	addresses := guardMethod(false, client.Check{Param: "p", At: "[]", Is: client.IsDocAddress})
	leaf := guardMethod(false, client.Check{Param: "n", Is: client.IsName}, client.Check{Param: "p", Is: client.IsLeaf})
	ids := func(v ...any) client.Params {
		items := make([]map[string]any, 0, len(v))
		for _, x := range v {
			items = append(items, map[string]any{"id": x})
		}

		return client.Params{"p": items}
	}

	runGuardCases(t, f, c, map[string]guardCase{
		"NAS path":                {check(client.IsNASPath, 2), client.Params{"p": "/tfacc-a/b"}, true},
		"NAS path too shallow":    {check(client.IsNASPath, 2), client.Params{"p": "/tfacc-a"}, false},
		"NAS share root, depth 1": {check(client.IsNASPath, 1), client.Params{"p": "/tfacc-a"}, true},
		"NAS share root, depth 0": {check(client.IsNASPath, 0), client.Params{"p": "/tfacc-a"}, true},
		"NAS path outside":        {check(client.IsNASPath, 1), client.Params{"p": "/production/tfacc-a"}, false},
		"NAS path unclean":        {check(client.IsNASPath, 1), client.Params{"p": "/tfacc-a/../production"}, false},
		"NAS path relative":       {check(client.IsNASPath, 1), client.Params{"p": "tfacc-a/b"}, false},
		"volume path as NAS path": {check(client.IsNASPath, 1), client.Params{"p": "/volume1/tfacc-a"}, false},

		"real path":             {check(client.IsRealPath, 2), client.Params{"p": "/volume1/tfacc-a/b"}, true},
		"real path share root":  {check(client.IsRealPath, 1), client.Params{"p": "/volume12/tfacc-a"}, true},
		"real path too shallow": {check(client.IsRealPath, 2), client.Params{"p": "/volume1/tfacc-a"}, false},
		"real path outside":     {check(client.IsRealPath, 1), client.Params{"p": "/volume1/production/tfacc-a"}, false},
		"real path no volume":   {check(client.IsRealPath, 1), client.Params{"p": "/tfacc-a/b"}, false},
		"real path bare volume": {check(client.IsRealPath, 1), client.Params{"p": "/volume1"}, false},
		"real path unclean":     {check(client.IsRealPath, 1), client.Params{"p": "/volume1/tfacc-a/../production"}, false},

		"numeric id":              {seen(""), ids(42), true},
		"id as a string":          {seen(""), ids("42"), true},
		"int64 id":                {id, client.Params{"p": int64(42)}, true},
		"large id stays decimal":  {id, client.Params{"p": 1000000}, true},
		"string id":               {id, client.Params{"p": "uuid-1"}, true},
		"id seen on another name": {seen(""), ids(43), false},
		"id never seen":           {seen(""), ids(45), false},
		"id in another scope":     {seen(""), ids(44), false},
		"id in its own scope":     {seen("SYNO.Test.Other"), ids(44), true},
		"one id of two unseen":    {seen(""), ids(42, 45), false},
		"fractional id":           {seen(""), ids(42.5), false},

		"allowed image":              {allowed("image"), client.Params{"p": "busybox"}, true},
		"allowed image with a tag":   {allowed("image"), client.Params{"p": "busybox:1.36"}, true},
		"pinned tag":                 {allowed("image"), client.Params{"p": "alpine:3.20"}, true},
		"other tag of a pinned one":  {allowed("image"), client.Params{"p": "alpine:latest"}, false},
		"image not listed":           {allowed("image"), client.Params{"p": "nginx"}, false},
		"name sharing a prefix":      {allowed("image"), client.Params{"p": "busybox2"}, false},
		"registry port is not a tag": {allowed("image"), client.Params{"p": "busybox:5000/evil"}, false},
		"digest is not a tag":        {allowed("image"), client.Params{"p": "busybox:x@sha256"}, false},
		"empty tag":                  {allowed("image"), client.Params{"p": "busybox:"}, false},
		"allowed package":            {allowed("package"), client.Params{"p": "PDFViewer"}, true},
		"package from another class": {allowed("package"), client.Params{"p": "busybox"}, false},
		"class without a list":       {allowed("registry"), client.Params{"p": "busybox"}, false},

		"documentation address":    {check(client.IsDocAddress, 0), client.Params{"p": "192.0.2.10"}, true},
		"documentation CIDR":       {check(client.IsDocAddress, 0), client.Params{"p": "198.51.100.0/25"}, true},
		"third documentation net":  {check(client.IsDocAddress, 0), client.Params{"p": "203.0.113.255"}, true},
		"documentation IPv6":       {check(client.IsDocAddress, 0), client.Params{"p": "2001:db8::1"}, true},
		"documentation IPv6 CIDR":  {check(client.IsDocAddress, 0), client.Params{"p": "2001:db8:1::/48"}, true},
		"CIDR wider than the net":  {check(client.IsDocAddress, 0), client.Params{"p": "192.0.2.0/8"}, false},
		"IPv6 CIDR wider":          {check(client.IsDocAddress, 0), client.Params{"p": "2001:db8::/16"}, false},
		"real address":             {check(client.IsDocAddress, 0), client.Params{"p": "172.17.0.4"}, false},
		"neighbouring address":     {check(client.IsDocAddress, 0), client.Params{"p": "192.0.3.1"}, false},
		"mapped IPv4":              {check(client.IsDocAddress, 0), client.Params{"p": "::ffff:192.0.2.1"}, false},
		"address with a zone":      {check(client.IsDocAddress, 0), client.Params{"p": "2001:db8::1%eth0"}, false},
		"not an address":           {check(client.IsDocAddress, 0), client.Params{"p": "dsm.test"}, false},
		"list of doc addresses":    {addresses, client.Params{"p": []string{"192.0.2.1", "2001:db8::2"}}, true},
		"list with a real address": {addresses, client.Params{"p": []string{"192.0.2.1", "172.17.0.8"}}, false},

		"leaf with a path":   {leaf, client.Params{"n": "tfacc-a", "p": "a/b"}, false},
		"leaf":               {leaf, client.Params{"n": "tfacc-a", "p": "anything"}, true},
		"unknown check kind": {check(client.CheckKind(99), 0), client.Params{"p": "tfacc-a"}, false},
	})
}

// A write must identify its object; settings writes need the opt-in and still
// run their checks; optional checks pass on nothing and check what is there.
func TestWriteGuardFailsClosedAndSettings(t *testing.T) {
	t.Parallel()

	optionalName := client.Check{Param: "share", Is: client.IsName, Optional: true}
	optionalList := client.Check{Param: "rules", At: "[].path", Is: client.IsNASPath, Depth: 2, Optional: true}
	rules := func(paths ...string) []map[string]any {
		out := make([]map[string]any, 0, len(paths))
		for _, p := range paths {
			out = append(out, map[string]any{"path": p})
		}

		return out
	}

	cases := func(settings bool) map[string]guardCase {
		return map[string]guardCase{
			"no checks":                       {guardMethod(false), client.Params{"x": "tfacc-a"}, false},
			"leaf check only":                 {guardMethod(false, client.Check{Param: "p", Is: client.IsLeaf}), client.Params{"p": "tfacc-a"}, false},
			"optional check only":             {guardMethod(false, optionalName), client.Params{"share": "tfacc-a"}, false},
			"settings, no checks":             {guardMethod(true), client.Params{"x": 1}, settings},
			"settings, optional ones absent":  {guardMethod(true, optionalName, optionalList), client.Params{"x": 1}, settings},
			"settings, optional ones empty":   {guardMethod(true, optionalName, optionalList), client.Params{"share": "", "rules": []any{}}, settings},
			"settings, key missing in item":   {guardMethod(true, optionalList), client.Params{"rules": []map[string]any{{"other": 1}}}, settings},
			"settings, prefixed names":        {guardMethod(true, optionalName, optionalList), client.Params{"share": "tfacc-a", "rules": rules("/tfacc-a/x")}, settings},
			"settings, name outside":          {guardMethod(true, optionalName), client.Params{"share": "production"}, false},
			"settings, one path of two out":   {guardMethod(true, optionalList), client.Params{"rules": rules("/tfacc-a/x", "/production/x")}, false},
			"settings, optional path shallow": {guardMethod(true, optionalList), client.Params{"rules": rules("/tfacc-a")}, false},
		}
	}

	for _, settings := range []bool{false, true} {
		f := guardFake(t)
		c := newClient(t, client.Config{
			Endpoint: f.URL(), Username: f.Username, Password: client.NewSecret(f.Password), InsecureSkipVerify: true,
			WritePrefix: "tfacc-", WriteSettings: settings,
		})

		runGuardCases(t, f, c, cases(settings))
	}
}

// Without a write prefix the guard is off.
func TestWriteGuardOff(t *testing.T) {
	t.Parallel()

	f := guardFake(t)
	c := fakeClient(t, f)

	runGuardCases(t, f, c, map[string]guardCase{
		"unguarded write": {guardMethod(false), client.Params{"x": "production"}, true},
		"settings write":  {guardMethod(true), client.Params{"x": "production"}, true},
	})
}

func TestWriteGuardMessages(t *testing.T) {
	t.Parallel()

	f := guardFake(t)
	c := guardedClient(t, f)
	ctx := context.Background()

	byName := guardMethod(false, client.Check{Param: "p", At: "[].name", Is: client.IsName})
	plain := guardMethod(false, client.Check{Param: "p", Is: client.IsName})

	cases := map[string]struct {
		m    client.Method
		p    client.Params
		want string
	}{
		"name":     {byName, client.Params{"p": []map[string]any{{"name": "production"}}}, `write guard: target "production" does not start with "tfacc-"`},
		"selector": {byName, client.Params{"p": []any{}}, `write guard: "[].name" in parameter "p" selects nothing`},
		"missing":  {plain, client.Params{}, `write guard: parameter "p" is missing`},
		"no check": {guardMethod(false), client.Params{}, `write guard: the method names no target parameter`},
		"settings": {guardMethod(true), client.Params{}, `write guard: settings writes are not allowed on this DSM`},
		"secret":   {plain, client.Params{"p": client.NewSecret("hunter2")}, `write guard: "p" cannot be read`},
	}

	// Each says which setting is on: nobody but an acceptance run sets it.
	const suffix = "; refusing to send while SYNOLOGY_ACC_WRITE_PREFIX, the acceptance tests' setting, is set"

	for label, tc := range cases {
		err := c.Call(ctx, tc.m, tc.p, nil)

		var requestErr *client.RequestError
		if !errors.As(err, &requestErr) || !strings.HasSuffix(err.Error(), tc.want+suffix) {
			t.Errorf("%s: %v; want it to end %q", label, err, tc.want+suffix)
		}

		if strings.Contains(fmt.Sprint(err), "hunter2") {
			t.Errorf("%s: the error quotes a secret", label)
		}
	}
}

// A refusal of an unseen id names the parameter and selector, never the
// value: an id may be a bearer secret, such as a sharing link's, and the
// refusal is a safe error that a diagnostic shows as it is.
func TestWriteGuardSeenIDRefusalOmitsTheValue(t *testing.T) {
	t.Parallel()

	f := guardFake(t)
	c := guardedClient(t, f)

	const secret = "AbCdEfGhSecret"

	for label, tc := range map[string]struct {
		m    client.Method
		p    client.Params
		want string
	}{
		"plain":    {guardMethod(false, client.Check{Param: "p", Is: client.IsSeenID}), client.Params{"p": secret}, `"p"`},
		"selected": {guardMethod(false, client.Check{Param: "p", At: "[].id", Is: client.IsSeenID}), client.Params{"p": []map[string]any{{"id": secret}}}, `"[].id" in parameter "p"`},
	} {
		err := c.Call(context.Background(), tc.m, tc.p, nil)

		switch {
		case !refusedByGuard(err):
			t.Errorf("%s: not refused by the guard: %v", label, err)
		case strings.Contains(err.Error(), secret):
			t.Errorf("%s: the refusal quotes the id: %s", label, strings.ReplaceAll(err.Error(), secret, "<ID>"))
		case !strings.Contains(err.Error(), tc.want):
			t.Errorf("%s: the refusal does not name %s: %s", label, tc.want, err)
		}
	}
}
