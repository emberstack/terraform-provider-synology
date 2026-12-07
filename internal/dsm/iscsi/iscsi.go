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

// GiB is the unit of LUN sizes in DSM's iSCSI Manager.
const GiB = int64(1) << 30

// LUN statuses the provider acts on.
const (
	StatusNormal   = "normal"
	StatusDeleting = "deleting"
)

// LUN types. The provider creates only TypeThin, a thin LUN on a Btrfs volume.
// TypeThick is a name DSM's type list carries; what DSM creates under it is
// unverified, so the provider never creates one.
const (
	TypeThin  = "BLUN"
	TypeThick = "BLUN_THICK"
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
	return (l.ActionLocked != nil && *l.ActionLocked) || l.Status == nil || *l.Status != StatusNormal
}

// Deleting reports a LUN DSM is deleting.
func (l LUN) Deleting() bool {
	return l.Status != nil && *l.Status == StatusDeleting
}

// IsMapped reports a LUN some target presents.
func (l LUN) IsMapped() bool {
	return l.Mapped != nil && *l.Mapped
}

// Target is one iSCSI target. ID and Name are always set.
type Target struct {
	ID   int64
	Name string
	IQN  *string
	// AuthType is 0 (none), 1 (CHAP) or 2 (mutual CHAP).
	AuthType   *int64
	User       *string
	MutualUser *string
	Enabled    *bool
	Status     *string
	// LUNs are the uuids of the LUNs the target presents, sorted.
	LUNs []string
	// Sessions counts the initiators connected now.
	Sessions int
}

// IDString is the target id as the writes take it.
func (t Target) IDString() string {
	return strconv.FormatInt(t.ID, 10)
}

// ListLUNs returns every LUN, sorted by name. Each is registered with the
// write guard under its name.
func ListLUNs(ctx context.Context, c *client.Client) ([]LUN, error) {
	var top dsm.Object

	err := c.Call(ctx, MethodLUNList, client.Params{
		"types":      LUNTypes,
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
			LUNs:       []string{},
		}

		c.SeeID(targetAPI, t.IDString(), t.Name)

		var mapped []dsm.Object
		if raw, ok := o["mapped_luns"]; ok && json.Unmarshal(raw, &mapped) == nil {
			for _, m := range mapped {
				if uuid := m.String("lun_uuid"); uuid != nil {
					t.LUNs = append(t.LUNs, *uuid)
				}
			}
		}

		slices.Sort(t.LUNs)

		var sessions []json.RawMessage
		if raw, ok := o["connected_sessions"]; ok && json.Unmarshal(raw, &sessions) == nil {
			t.Sessions = len(sessions)
		}

		out = append(out, t)
	}

	slices.SortFunc(out, func(a, b Target) int { return strings.Compare(a.Name, b.Name) })

	return out, nil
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
