package share

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"sort"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// PrincipalType is DSM's user_group_type.
type PrincipalType string

const (
	LocalUser  PrincipalType = "local_user"
	LocalGroup PrincipalType = "local_group"
)

// Access levels as the provider names them. AccessNone means no explicit
// permission: the principal gets whatever its groups grant.
const (
	AccessNone      = ""
	AccessDeny      = "deny"
	AccessReadOnly  = "read_only"
	AccessReadWrite = "read_write"
)

// ValidAccess reports whether a configured access level is one the provider
// writes.
func ValidAccess(a string) bool {
	return a == AccessDeny || a == AccessReadOnly || a == AccessReadWrite
}

// AccessRank orders access levels by how much they grant.
func AccessRank(a string) int {
	switch a {
	case AccessDeny:
		return -1
	case AccessReadOnly:
		return 1
	case AccessReadWrite:
		return 2
	default:
		return 0
	}
}

// PermissionRow is one principal's permission row as DSM listed it. raw keeps
// every field, so a row goes back to DSM exactly as it came, apart from the
// access flags a write changes.
type PermissionRow struct {
	Name   string
	Access string
	raw    map[string]json.RawMessage
}

// Grants are the explicit permissions of one principal type: name to access
// level.
type Grants map[string]string

// Permissions are a shared folder's permission rows for both principal types.
type Permissions struct {
	Rows map[PrincipalType][]PermissionRow
}

// Explicit returns the principals of type t with an explicit permission.
func (s Permissions) Explicit(t PrincipalType) Grants {
	p := Grants{}
	for _, r := range s.Rows[t] {
		if r.Access != AccessNone {
			p[r.Name] = r.Access
		}
	}

	return p
}

// Has reports whether DSM listed a principal of type t named name.
func (s Permissions) Has(t PrincipalType, name string) bool {
	for _, r := range s.Rows[t] {
		if r.Name == name {
			return true
		}
	}

	return false
}

// LockPermissions holds the in-process lock for one shared folder's
// permissions until the returned function is called.
func LockPermissions(c *client.Client, share string) func() {
	return dsm.Serialize(c, permissionAPI+"/"+share)
}

// LockPermissionsAcross holds the lock for one shared folder's permissions
// across provider processes until the returned function is called: a lock
// the operating system holds on a file keyed by the endpoint and the shared
// folder (dsm.SerializeAcross), then the in-process lock LockPermissions
// takes. It waits until the lock is free or ctx is done.
func LockPermissionsAcross(ctx context.Context, c *client.Client, share string) (func(), error) {
	return dsm.SerializeAcross(ctx, c, permissionAPI+"/"+share, fmt.Sprintf("the permissions of shared folder %q", share))
}

// ReadPermissions lists both principal types for a shared folder. It fails on
// any row it cannot read with certainty, so a write is never built from a
// guess, and with a CustomPermissionError for a row the provider cannot
// manage.
func ReadPermissions(ctx context.Context, c *client.Client, share string) (Permissions, error) {
	s := Permissions{Rows: map[PrincipalType][]PermissionRow{}}

	for _, t := range []PrincipalType{LocalUser, LocalGroup} {
		rows, err := listPermissions(ctx, c, share, t)
		if err != nil {
			return Permissions{}, err
		}

		s.Rows[t] = rows
	}

	return s, nil
}

func listPermissions(ctx context.Context, c *client.Client, share string, t PrincipalType) ([]PermissionRow, error) {
	var data struct {
		Items []map[string]json.RawMessage `json:"items"`
		Total *int                         `json:"total"`
	}

	err := c.Call(ctx, MethodPermissionList, client.Params{
		"name":            share,
		"offset":          0,
		"limit":           -1,
		"action":          "enum",
		"user_group_type": string(t),
	}, &data)
	if err != nil {
		return nil, err
	}

	unexpected := func(what string) error {
		return &client.UnexpectedReplyError{API: MethodPermissionList.API, Method: MethodPermissionList.Name, What: what}
	}

	if data.Items == nil || data.Total == nil || *data.Total != len(data.Items) {
		return nil, unexpected("the permission list is incomplete")
	}

	rows := make([]PermissionRow, 0, len(data.Items))
	seen := map[string]bool{}

	for _, item := range data.Items {
		var name string
		if json.Unmarshal(item["name"], &name) != nil || name == "" {
			return nil, unexpected("a permission row has no principal name")
		}

		if seen[name] {
			return nil, unexpected("a principal is listed twice")
		}

		seen[name] = true

		var ro, rw, deny bool
		for key, target := range map[string]*bool{"is_readonly": &ro, "is_writable": &rw, "is_deny": &deny} {
			if !readFlag(item, key, target) {
				return nil, unexpected("a permission row lacks " + key)
			}
		}

		// A custom permission is an access-control entry the three flags do
		// not express; writing over it would destroy it unseen. A row
		// without the key has none.
		var custom bool
		if _, ok := item["is_custom"]; ok && !readFlag(item, "is_custom", &custom) {
			return nil, unexpected("a permission row has an unreadable is_custom")
		}

		if custom {
			return nil, &CustomPermissionError{Type: t, Name: name, Share: share}
		}

		access := AccessNone
		switch {
		case btoi(ro)+btoi(rw)+btoi(deny) > 1:
			return nil, unexpected("a permission row sets more than one access flag")
		case deny:
			access = AccessDeny
		case rw:
			access = AccessReadWrite
		case ro:
			access = AccessReadOnly
		}

		rows = append(rows, PermissionRow{Name: name, Access: access, raw: item})
	}

	return rows, nil
}

// readFlag reads a boolean field of a permission row; absent, null or of
// another type, it is unreadable.
func readFlag(item map[string]json.RawMessage, key string, target *bool) bool {
	raw, ok := item[key]

	return ok && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && json.Unmarshal(raw, target) == nil
}

func btoi(b bool) int {
	if b {
		return 1
	}

	return 0
}

// PermissionStep is one permission write: Target is the complete explicit
// policy of one principal type after the write, so a principal it leaves out
// ends with no explicit permission.
type PermissionStep struct {
	Type   PrincipalType
	Target Grants
}

// PlanPermissions orders the writes that take a share from current to desired: every
// restrictive change first, for both types, then every widening one, so no
// principal ever holds more access than either policy grants. A type whose
// policy does not change gets no write.
func PlanPermissions(current Permissions, desired map[PrincipalType]Grants) []PermissionStep {
	applied := map[PrincipalType]Grants{
		LocalUser:  current.Explicit(LocalUser),
		LocalGroup: current.Explicit(LocalGroup),
	}

	var steps []PermissionStep

	for _, restrictive := range []bool{true, false} {
		for _, t := range []PrincipalType{LocalUser, LocalGroup} {
			target := maps.Clone(applied[t])
			changed := false

			names := map[string]bool{}
			for n := range applied[t] {
				names[n] = true
			}

			for n := range desired[t] {
				names[n] = true
			}

			for n := range names {
				want, have := desired[t][n], applied[t][n]
				if want == have {
					continue
				}

				if restrictive == (AccessRank(want) < AccessRank(have)) {
					changed = true
					if want == AccessNone {
						delete(target, n)
					} else {
						target[n] = want
					}
				}
			}

			if changed {
				steps = append(steps, PermissionStep{Type: t, Target: target})
				applied[t] = target
			}
		}
	}

	return steps
}

// Applied returns the permissions as they stand after step: the step's rows
// carry their new access, so the next step sends only what it changes itself.
func (s Permissions) Applied(step PermissionStep) Permissions {
	out := Permissions{Rows: maps.Clone(s.Rows)}
	rows := make([]PermissionRow, len(s.Rows[step.Type]))

	for i, r := range s.Rows[step.Type] {
		if want := step.Target[r.Name]; want != r.Access {
			r = r.with(want)
		}

		rows[i] = r
	}

	out.Rows[step.Type] = rows

	return out
}

// WritePermissions sends one step. DSM merges, so only the rows whose access
// changes are sent: each as DSM listed it, with only its three access flags
// replaced. A step that changes nothing sends nothing.
func WritePermissions(ctx context.Context, c *client.Client, share string, current Permissions, step PermissionStep) error {
	rows := current.Rows[step.Type]
	payload := make([]map[string]json.RawMessage, 0, len(rows))

	for _, r := range rows {
		if want := step.Target[r.Name]; want != r.Access {
			payload = append(payload, r.with(want).raw)
		}
	}

	for n := range step.Target {
		if !current.Has(step.Type, n) {
			return &client.RequestError{API: MethodPermissionSet.API, Method: MethodPermissionSet.Name,
				What: fmt.Sprintf("DSM lists no %s named %q", step.Type, n)}
		}
	}

	if len(payload) == 0 {
		return nil
	}

	return c.Call(ctx, MethodPermissionSet, client.Params{
		"name":            share,
		"user_group_type": string(step.Type),
		"permissions":     payload,
	}, nil)
}

// with returns the row with access want: every field as DSM listed it, only
// the three access flags replaced.
func (r PermissionRow) with(want string) PermissionRow {
	raw := maps.Clone(r.raw)
	raw["is_readonly"] = jsonBool(want == AccessReadOnly)
	raw["is_writable"] = jsonBool(want == AccessReadWrite)
	raw["is_deny"] = jsonBool(want == AccessDeny)

	return PermissionRow{Name: r.Name, Access: want, raw: raw}
}

func jsonBool(b bool) json.RawMessage {
	if b {
		return json.RawMessage("true")
	}

	return json.RawMessage("false")
}

// Names returns the sorted keys of p.
func (p Grants) Names() []string {
	names := make([]string, 0, len(p))
	for n := range p {
		names = append(names, n)
	}

	sort.Strings(names)

	return names
}

// CustomPermissionError reports a principal with a custom (advanced)
// permission on a shared folder: an access-control entry the three access
// levels cannot express, which a write would destroy unseen.
type CustomPermissionError struct {
	Type  PrincipalType
	Name  string
	Share string
}

func (e *CustomPermissionError) Error() string {
	return fmt.Sprintf("%s %q has a custom permission on shared folder %q, which the provider does not manage", e.Type, e.Name, e.Share)
}

// SafeError marks the message as free of secrets.
func (e *CustomPermissionError) SafeError() {}

// Grant is one principal's row with its effective access, as the permissions
// data source reports it.
type Grant struct {
	Name string
	// Access is the explicit access: AccessNone, AccessReadOnly,
	// AccessReadWrite or AccessDeny.
	Access string
	// Effective is DSM's inherit value: rw, ro, - (none), or another value
	// DSM uses.
	Effective *string
	Custom    bool
	Admin     *bool
}

// ReadGrants lists one principal type's rows with their effective access
// (with_inherit). Unlike ReadPermissions, a custom row is reported, not
// refused: nothing is written from it.
func ReadGrants(ctx context.Context, c *client.Client, share string, t PrincipalType) ([]Grant, error) {
	var data json.RawMessage

	err := c.Call(ctx, MethodPermissionList, client.Params{
		"name":            share,
		"offset":          0,
		"limit":           -1,
		"action":          "enum",
		"user_group_type": string(t),
		"with_inherit":    true,
	}, &data)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodPermissionList, data, "items")
	if err != nil {
		return nil, err
	}

	grants := make([]Grant, 0, len(items))
	for _, item := range items {
		name := item.String("name")
		ro, rw, deny := item.Bool("is_readonly"), item.Bool("is_writable"), item.Bool("is_deny")
		if name == nil || ro == nil || rw == nil || deny == nil {
			return nil, &client.UnexpectedReplyError{API: MethodPermissionList.API, Method: MethodPermissionList.Name, What: "a permission row lacks its name or an access flag"}
		}

		g := Grant{Name: *name, Effective: item.String("inherit"), Admin: item.Bool("is_admin")}
		if custom := item.Bool("is_custom"); custom != nil {
			g.Custom = *custom
		}

		switch {
		case *deny:
			g.Access = AccessDeny
		case *rw:
			g.Access = AccessReadWrite
		case *ro:
			g.Access = AccessReadOnly
		}

		grants = append(grants, g)
	}

	return grants, nil
}
