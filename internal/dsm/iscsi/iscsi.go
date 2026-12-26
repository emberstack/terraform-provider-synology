package iscsi

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// GiB is the unit of LUN sizes in SAN Manager. The API takes bytes.
const GiB = int64(1) << 30

// LUN statuses the provider acts on.
const (
	statusNormal   = "normal"
	statusDeleting = "deleting"
)

// TypeThin is the only LUN type the provider creates: a thin LUN on a Btrfs
// volume. What DSM creates under the other names of its type list, such as
// BLUN_THICK, is unverified.
const TypeThin = "BLUN"

// What a target's auth_type asks of initiators: nothing, CHAP, or CHAP both
// ways.
const (
	AuthNone       = int64(0)
	AuthCHAP       = int64(1)
	AuthMutualCHAP = int64(2)
)

// LUN is one iSCSI LUN. UUID and Name are always set; other fields DSM did
// not return are nil.
type LUN struct {
	UUID        string
	Name        string
	Description *string
	// Location is the volume, such as /volume1.
	Location *string
	// Type is DSM's type name, such as BLUN (thin, on Btrfs).
	Type *string
	// Status is DSM's status, such as normal or deleting.
	Status        *string
	Size          *int64
	AllocatedSize *int64
	Mapped        *bool
	ActionLocked  *bool
}

// Busy reports a LUN DSM is still working on: locked for an action, or in a
// status other than normal.
func (l LUN) Busy() bool {
	return (l.ActionLocked != nil && *l.ActionLocked) || l.Status == nil || *l.Status != statusNormal
}

// Deleting reports a LUN DSM is deleting.
func (l LUN) Deleting() bool {
	return l.Status != nil && *l.Status == statusDeleting
}

// Target is one iSCSI target. ID and Name are always set.
type Target struct {
	ID   int64
	Name string
	IQN  *string
	// AuthType is AuthNone, AuthCHAP or AuthMutualCHAP.
	AuthType *int64
	// User and MutualUser are the names DSM lists, also for a mode that does
	// not use them: see CHAPUser and MutualCHAPUser.
	User       *string
	MutualUser *string
	Enabled    *bool
	Status     *string
	// LUNs are the uuids of the LUNs the target presents, sorted.
	LUNs []string
	// Sessions counts the initiators connected now.
	Sessions int
}

// CHAPUser is the user initiators authenticate with, or nil when the target
// asks for none.
func (t Target) CHAPUser() *string {
	if t.AuthType == nil || (*t.AuthType != AuthCHAP && *t.AuthType != AuthMutualCHAP) {
		return nil
	}

	return t.User
}

// MutualCHAPUser is the user the target authenticates to initiators with, or
// nil when it does not.
func (t Target) MutualCHAPUser() *string {
	if t.AuthType == nil || *t.AuthType != AuthMutualCHAP {
		return nil
	}

	return t.MutualUser
}

// targetParam is a target id as the writes take it.
func targetParam(id int64) string {
	return strconv.FormatInt(id, 10)
}

// ListLUNs returns every LUN, sorted by name. Each is registered with the
// write guard under its name.
func ListLUNs(ctx context.Context, c *client.Client) ([]LUN, error) {
	var top dsm.Object

	err := c.Call(ctx, MethodLUNList, client.Params{
		"types":      lunTypes,
		"additional": []string{"is_action_locked", "is_mapped", "allocated_size", "status"},
	}, &top)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodLUNList, top["luns"])
	if err != nil {
		return nil, err
	}

	out := make([]LUN, 0, len(items))
	seen := map[string]bool{}

	for _, o := range items {
		uuid, name := o.String("uuid"), o.String("name")
		if uuid == nil || *uuid == "" || name == nil || *name == "" {
			return nil, &client.UnexpectedReplyError{API: lunAPI, Method: MethodLUNList.Name, What: "a LUN lacks its uuid or name"}
		}

		if seen[*name] {
			return nil, &client.UnexpectedReplyError{API: lunAPI, Method: MethodLUNList.Name, What: "two LUNs share a name"}
		}

		seen[*name] = true

		c.SeeID(lunAPI, *uuid, *name)

		out = append(out, LUN{
			UUID:          *uuid,
			Name:          *name,
			Description:   o.String("description"),
			Location:      o.String("location"),
			Type:          o.String("type_str"),
			Status:        o.String("status"),
			Size:          o.Int("size"),
			AllocatedSize: o.Int("allocated_size"),
			Mapped:        o.Bool("is_mapped"),
			ActionLocked:  o.Bool("is_action_locked"),
		})
	}

	slices.SortFunc(out, func(a, b LUN) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// FindLUN returns the LUN named exactly name, or found=false.
func FindLUN(ctx context.Context, c *client.Client, name string) (LUN, bool, error) {
	luns, err := ListLUNs(ctx, c)
	if err != nil {
		return LUN{}, false, err
	}

	for _, l := range luns {
		if l.Name == name {
			return l, true, nil
		}
	}

	return LUN{}, false, nil
}

// LUNNames returns every LUN name.
func LUNNames(ctx context.Context, c *client.Client) ([]string, error) {
	luns, err := ListLUNs(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(luns))
	for _, l := range luns {
		names = append(names, l.Name)
	}

	return names, nil
}

// ListTargets returns every target, sorted by name, without CHAP passwords.
// Each is registered with the write guard under its name.
func ListTargets(ctx context.Context, c *client.Client) ([]Target, error) {
	var top dsm.Object

	err := c.Call(ctx, MethodTargetList, client.Params{
		"additional": []string{"mapped_lun", "connected_sessions", "status"},
	}, &top)
	if err != nil {
		return nil, err
	}

	items, err := dsm.DecodeArray(MethodTargetList, top["targets"])
	if err != nil {
		return nil, err
	}

	out := make([]Target, 0, len(items))
	seen := map[string]bool{}

	for _, o := range items {
		id, name := o.Int("target_id"), o.String("name")
		if id == nil || name == nil || *name == "" {
			return nil, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetList.Name, What: "a target lacks its target_id or name"}
		}

		if seen[*name] {
			return nil, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetList.Name, What: "two targets share a name"}
		}

		seen[*name] = true

		t := Target{
			ID:         *id,
			Name:       *name,
			IQN:        o.String("iqn"),
			AuthType:   o.Int("auth_type"),
			User:       o.String("user"),
			MutualUser: o.String("mutual_user"),
			Enabled:    o.Bool("is_enabled"),
			Status:     o.String("status"),
		}

		if t.LUNs, err = mappedLUNs(o); err != nil {
			return nil, err
		}

		if t.Sessions, err = connectedSessions(o); err != nil {
			return nil, err
		}

		c.SeeID(targetAPI, targetParam(t.ID), t.Name)

		out = append(out, t)
	}

	slices.SortFunc(out, func(a, b Target) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
}

// mappedLUNs reads the uuids of the LUNs a listed target presents, sorted. An
// absent list reads as empty: whether DSM lists one for every target was not
// recorded. A list the provider cannot read is an error, because it would
// otherwise pass for a target that presents nothing.
func mappedLUNs(target dsm.Object) ([]string, error) {
	var mapped []dsm.Object

	if raw, ok := target["mapped_luns"]; ok {
		if err := json.Unmarshal(raw, &mapped); err != nil {
			return nil, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetList.Name, What: "a target's mapped_luns is not an array of objects"}
		}
	}

	uuids := make([]string, 0, len(mapped))

	for _, m := range mapped {
		uuid := m.String("lun_uuid")
		if uuid == nil || *uuid == "" {
			return nil, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetList.Name, What: "a mapped LUN lacks its lun_uuid"}
		}

		uuids = append(uuids, *uuid)
	}

	slices.Sort(uuids)

	return uuids, nil
}

// connectedSessions counts the sessions of a listed target. An absent list
// reads as none, as for mappedLUNs. The items are not looked into: DSM was
// never recorded listing one.
func connectedSessions(target dsm.Object) (int, error) {
	var sessions []json.RawMessage

	if raw, ok := target["connected_sessions"]; ok {
		if err := json.Unmarshal(raw, &sessions); err != nil {
			return 0, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetList.Name, What: "a target's connected_sessions is not an array"}
		}
	}

	return len(sessions), nil
}

// FindTarget returns the target named exactly name, or found=false.
func FindTarget(ctx context.Context, c *client.Client, name string) (Target, bool, error) {
	targets, err := ListTargets(ctx, c)
	if err != nil {
		return Target{}, false, err
	}

	for _, t := range targets {
		if t.Name == name {
			return t, true, nil
		}
	}

	return Target{}, false, nil
}

// TargetNames returns every target name.
func TargetNames(ctx context.Context, c *client.Client) ([]string, error) {
	targets, err := ListTargets(ctx, c)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(targets))
	for _, t := range targets {
		names = append(names, t.Name)
	}

	return names, nil
}
