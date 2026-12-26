package iscsi

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// devAttribs are the device attributes SAN Manager gives a thin LUN on Btrfs:
// write-same, compare-and-write and extended copy on, unmap off, snapshots on.
func devAttribs() []map[string]any {
	return []map[string]any{
		{"dev_attrib": "emulate_tpws", "enable": 1},
		{"dev_attrib": "emulate_caw", "enable": 1},
		{"dev_attrib": "emulate_3pc", "enable": 1},
		{"dev_attrib": "emulate_tpu", "enable": 0},
		{"dev_attrib": "can_snapshot", "enable": 1},
	}
}

// CreateLUN creates a thin LUN of size bytes on the Btrfs volume location and
// returns its uuid. The uuid is registered with the write guard under name.
// LUN writes are serialised: DSM hands out LUN ids by itself, and a delete
// runs on while DSM lists the LUN as deleting. What DSM does with writes that
// overlap was not recorded.
func CreateLUN(ctx context.Context, c *client.Client, name, description, location string, size int64) (string, error) {
	defer dsm.Serialize(c, lunAPI)()

	var data struct {
		UUID *string `json:"uuid"`
	}

	err := c.Call(ctx, MethodLUNCreate, client.Params{
		"name":        name,
		"description": description,
		"location":    location,
		"size":        size,
		"type":        TypeThin,
		"dev_attribs": devAttribs(),
	}, &data)
	if err != nil {
		return "", err
	}

	if data.UUID == nil || *data.UUID == "" {
		return "", &client.UnexpectedReplyError{API: lunAPI, Method: MethodLUNCreate.Name, What: "the reply has no uuid"}
	}

	c.SeeID(lunAPI, *data.UUID, name)

	return *data.UUID, nil
}

// SetLUN writes a LUN's description, and grows it to size bytes when size
// is not zero. DSM keeps what the request leaves out.
func SetLUN(ctx context.Context, c *client.Client, uuid, description string, size int64) error {
	defer dsm.Serialize(c, lunAPI)()

	p := client.Params{"uuid": uuid, "description": description}
	if size > 0 {
		p["new_size"] = size
	}

	return c.Call(ctx, MethodLUNSet, p, nil)
}

// DeleteLUN deletes a LUN, also one a target presents, but never ignores
// DSM's soft feasibility warnings. DSM lists it with status deleting until it
// is gone.
func DeleteLUN(ctx context.Context, c *client.Client, uuid string) error {
	defer dsm.Serialize(c, lunAPI)()

	return c.Call(ctx, MethodLUNDelete, client.Params{"uuid": "", "uuids": []string{uuid}, "is_soft_feas_ignored": false}, nil)
}

// CHAP is a target's authentication. A password left zero is not sent, so
// DSM keeps the one it has.
type CHAP struct {
	// AuthType is AuthNone, AuthCHAP or AuthMutualCHAP.
	AuthType       int64
	User           string
	Password       client.Secret
	MutualUser     string
	MutualPassword client.Secret
}

// HasPassword reports whether a write of a sends a password, which no read
// can confirm.
func (a CHAP) HasPassword() bool {
	return !a.Password.IsZero() || !a.MutualPassword.IsZero()
}

func (a CHAP) params(p client.Params) {
	p["auth_type"] = a.AuthType
	if a.AuthType != AuthNone {
		p["user"] = a.User
	}

	if a.AuthType == AuthMutualCHAP {
		p["mutual_user"] = a.MutualUser
	}

	if !a.Password.IsZero() {
		p["password"] = a.Password
	}

	if !a.MutualPassword.IsZero() {
		p["mutual_password"] = a.MutualPassword
	}
}

// CreateTarget creates a target and returns its id, registered with the write
// guard under name. Target writes are serialised: DSM hands out ids by
// itself and reuses them. What it does with writes that overlap was not
// recorded.
func CreateTarget(ctx context.Context, c *client.Client, name, iqn string, auth CHAP) (int64, error) {
	defer dsm.Serialize(c, targetAPI)()

	p := client.Params{"name": name, "iqn": iqn}
	auth.params(p)

	var data struct {
		ID *int64 `json:"target_id"`
	}

	if err := c.Call(ctx, MethodTargetCreate, p, &data); err != nil {
		return 0, err
	}

	if data.ID == nil {
		return 0, &client.UnexpectedReplyError{API: targetAPI, Method: MethodTargetCreate.Name, What: "the reply has no target_id"}
	}

	c.SeeID(targetAPI, targetParam(*data.ID), name)

	return *data.ID, nil
}

// SetTarget writes a target's IQN and authentication. DSM keeps what the
// request leaves out.
func SetTarget(ctx context.Context, c *client.Client, id int64, iqn string, auth CHAP) error {
	defer dsm.Serialize(c, targetAPI)()

	p := client.Params{"target_id": targetParam(id), "iqn": iqn}
	auth.params(p)

	return c.Call(ctx, MethodTargetSet, p, nil)
}

// DeleteTarget deletes a target.
func DeleteTarget(ctx context.Context, c *client.Client, id int64) error {
	defer dsm.Serialize(c, targetAPI)()

	return c.Call(ctx, MethodTargetDelete, client.Params{"target_id": targetParam(id)}, nil)
}

// MapLUNs makes the target present the LUNs. Mapping writes are serialised
// with the other target writes.
func MapLUNs(ctx context.Context, c *client.Client, id int64, uuids []string) error {
	defer dsm.Serialize(c, targetAPI)()

	return c.Call(ctx, MethodTargetMapLUN, client.Params{"target_id": targetParam(id), "lun_uuids": uuids}, nil)
}

// UnmapLUNs stops the target presenting the LUNs.
func UnmapLUNs(ctx context.Context, c *client.Client, id int64, uuids []string) error {
	defer dsm.Serialize(c, targetAPI)()

	return c.Call(ctx, MethodTargetUnmapLUN, client.Params{"target_id": targetParam(id), "lun_uuids": uuids}, nil)
}
