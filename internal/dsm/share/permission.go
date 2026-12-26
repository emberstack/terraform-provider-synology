package share

import (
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

// PrincipalTypes are the principal types a shared folder's permissions cover, in
// the order the provider reads and writes them.
var PrincipalTypes = []PrincipalType{LocalUser, LocalGroup}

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
	raw    dsm.Object
}

// Grants are the explicit permissions of one principal type: name to access
// level.
type Grants map[string]string

// Permissions are a shared folder's permission rows for both principal types.
type Permissions struct {
	Rows map[PrincipalType][]PermissionRow
}

// Explicit returns the principals of type t with an explicit permission.
func (p Permissions) Explicit(t PrincipalType) Grants {
	explicit := Grants{}
	for _, r := range p.Rows[t] {
		if r.Access != AccessNone {
			explicit[r.Name] = r.Access
		}
	}

	return explicit
}

// Equal reports whether the explicit permissions of both principal types are
// exactly grants.
func (p Permissions) Equal(grants map[PrincipalType]Grants) bool {
	for _, t := range PrincipalTypes {
		if !maps.Equal(p.Explicit(t), grants[t]) {
			return false
		}
	}

	return true
}

// Has reports whether DSM listed a principal of type t named name.
func (p Permissions) Has(t PrincipalType, name string) bool {
	for _, r := range p.Rows[t] {
		if r.Name == name {
			return true
		}
	}

	return false
}

// PermissionsLockKey is the key of the lock on one shared folder's permissions
// (dsm.LockPath).
func PermissionsLockKey(share string) string {
	return permissionAPI + "/" + share
}

// LockPermissionsAcross holds the lock for one shared folder's permissions
// across provider processes until the returned function is called: a lock
// the operating system holds on a file keyed by the endpoint and the shared
// folder (dsm.SerializeAcross). It waits until the lock is free or ctx is done.
func LockPermissionsAcross(ctx context.Context, c *client.Client, share string) (func(), error) {
	return dsm.SerializeAcross(ctx, c, PermissionsLockKey(share), fmt.Sprintf("the permissions of shared folder %q", share))
}

// ReadPermissions lists both principal types for a shared folder. It fails on
// any row it cannot read with certainty, so a write is never built from a
// guess, and with a CustomPermissionError for a row the provider cannot
// manage.
func ReadPermissions(ctx context.Context, c *client.Client, share string) (Permissions, error) {
	p := Permissions{Rows: map[PrincipalType][]PermissionRow{}}

	for _, t := range PrincipalTypes {
		items, err := listPermissions(ctx, c, share, t, false)
		if err != nil {
			return Permissions{}, err
		}

		if p.Rows[t], err = decodeRows(items, share, t); err != nil {
			return Permissions{}, err
		}
	}

	return p, nil
}

// decodeRows reads the rows DSM listed for principals of type t, for a write to
// be built from.
func decodeRows(items []dsm.Object, share string, t PrincipalType) ([]PermissionRow, error) {
	rows := make([]PermissionRow, 0, len(items))
	seen := map[string]bool{}

	for _, item := range items {
		// A custom permission is an access-control entry the three flags do
		// not express; writing over it would destroy it unseen. A row
		// without the key has none. It is checked before the flags, so a
		// custom row is reported as one whatever flags it sets.
		if _, ok := item["is_custom"]; ok {
			custom, name := item.Bool("is_custom"), item.String("name")

			switch {
			case custom == nil:
				return nil, unexpectedPermissions("a permission row has an unreadable is_custom")
			case *custom && name != nil && *name != "":
				return nil, &CustomPermissionError{Type: t, Name: *name, Share: share}
			}
		}

		name, access, err := decodeRow(item, true)
		if err != nil {
			return nil, err
		}

		if seen[name] {
			return nil, unexpectedPermissions("a principal is listed twice")
		}

		seen[name] = true

		rows = append(rows, PermissionRow{Name: name, Access: access, raw: item})
	}

	return rows, nil
}

// listPermissions lists a shared folder's row for every principal of type t.
// withInherit adds each one's effective access.
func listPermissions(ctx context.Context, c *client.Client, share string, t PrincipalType, withInherit bool) ([]dsm.Object, error) {
	params := client.Params{
		"name":            share,
		"offset":          0,
		"limit":           -1,
		"action":          "enum",
		"user_group_type": string(t),
	}

	if withInherit {
		params["with_inherit"] = true
	}

	var data json.RawMessage
	if err := c.Call(ctx, MethodPermissionList, params, &data); err != nil {
		return nil, err
	}

	return dsm.DecodeList(MethodPermissionList, data, "items")
}

// decodeRow reads a row's principal and explicit access. strict, for rows a
// write is built from, refuses a row that sets more than one access flag;
// otherwise deny wins over read_write, and read_write over read_only.
func decodeRow(item dsm.Object, strict bool) (name, access string, err error) {
	n := item.String("name")
	ro, rw, deny := item.Bool("is_readonly"), item.Bool("is_writable"), item.Bool("is_deny")

	if n == nil || *n == "" || ro == nil || rw == nil || deny == nil {
		return "", "", unexpectedPermissions("a permission row lacks its name or an access flag")
	}

	if strict && ((*ro && *rw) || (*ro && *deny) || (*rw && *deny)) {
		return "", "", unexpectedPermissions("a permission row sets more than one access flag")
	}

	switch {
	case *deny:
		access = AccessDeny
	case *rw:
		access = AccessReadWrite
	case *ro:
		access = AccessReadOnly
	}

	return *n, access, nil
}

func unexpectedPermissions(what string) error {
	return &client.UnexpectedReplyError{API: MethodPermissionList.API, Method: MethodPermissionList.Name, What: what}
}

// PermissionStep is one permission write: Target is every explicit permission of
// one principal type after the write, so a principal it leaves out ends with
// none.
type PermissionStep struct {
	Type   PrincipalType
	Target Grants
}

// PlanPermissions orders the writes that take a share from current to desired:
// every restrictive change first, for both types, then every widening one, so no
// principal ever holds more access than either grants. A type whose permissions
// do not change gets no write.
func PlanPermissions(current Permissions, desired map[PrincipalType]Grants) []PermissionStep {
	applied := map[PrincipalType]Grants{
		LocalUser:  current.Explicit(LocalUser),
		LocalGroup: current.Explicit(LocalGroup),
	}

	var steps []PermissionStep

	for _, restrictive := range []bool{true, false} {
		for _, t := range PrincipalTypes {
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
func (p Permissions) Applied(step PermissionStep) Permissions {
	out := Permissions{Rows: maps.Clone(p.Rows)}
	rows := make([]PermissionRow, len(p.Rows[step.Type]))

	for i, r := range p.Rows[step.Type] {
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

// Names returns the sorted principals of g.
func (g Grants) Names() []string {
	names := make([]string, 0, len(g))
	for n := range g {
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

// PrincipalAccess is one principal's row with its effective access, as the
// permissions data source reports it.
type PrincipalAccess struct {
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

// ReadPrincipalAccess lists one principal type's rows with their effective
// access (with_inherit). Unlike ReadPermissions, a custom row is reported, not
// refused: nothing is written from it.
func ReadPrincipalAccess(ctx context.Context, c *client.Client, share string, t PrincipalType) ([]PrincipalAccess, error) {
	items, err := listPermissions(ctx, c, share, t, true)
	if err != nil {
		return nil, err
	}

	out := make([]PrincipalAccess, 0, len(items))
	for _, item := range items {
		name, access, err := decodeRow(item, false)
		if err != nil {
			return nil, err
		}

		custom := item.Bool("is_custom")
		out = append(out, PrincipalAccess{
			Name: name, Access: access, Effective: item.String("inherit"),
			Custom: custom != nil && *custom, Admin: item.Bool("is_admin"),
		})
	}

	return out, nil
}
