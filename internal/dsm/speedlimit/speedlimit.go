package speedlimit

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The owner types DSM keys limits by.
const (
	OwnerUser  = "local_user"
	OwnerGroup = "local_group"
)

// ProtocolFileStation is File Station's name in Protocols.
const ProtocolFileStation = "FileStation"

// The services DSM 7.4.1 limits: File Station, FTP (FTP, FTPS and SFTP) and
// rsync (Network Backup).
var Protocols = []string{ProtocolFileStation, "FTP", "NetworkBackup"}

// The policies. PolicyNone is what DSM reports for a principal whose limit
// was never set; once set, a limit can be disabled but never returns to it.
const (
	PolicyNone      = "notexist"
	PolicyDisabled  = "disabled"
	PolicyEnabled   = "enabled"
	PolicyScheduled = "scheduled"
)

// DefaultSchedule is DSM's schedule for a principal or service it holds none
// for: the first limit pair in every hour of the week.
var DefaultSchedule = strings.Repeat("1", 168)

// Limit is one principal's limit for one service.
type Limit struct {
	Name      string
	OwnerType string
	Protocol  string
	Policy    string
	// Upload and Download are the default pair (upload_limit_1,
	// download_limit_1), CustomUpload and CustomDownload the second pair a
	// schedule can choose (upload_limit_2, download_limit_2), in KB/s; 0 is
	// no limit.
	Upload, Download             int64
	CustomUpload, CustomDownload int64
	Schedule                     string
}

// Get returns the limits of one principal, one per service.
func Get(ctx context.Context, c *client.Client, ownerType, name string) ([]Limit, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodGet, client.Params{"name": name, "owner_type": ownerType}, &data); err != nil {
		return nil, err
	}

	raw, ok := data["bandwidths"]
	if !ok {
		return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "the reply has no bandwidths array"}
	}

	items, err := dsm.DecodeArray(MethodGet, raw)
	if err != nil {
		return nil, err
	}

	limits := make([]Limit, 0, len(items))
	for _, item := range items {
		l, ok := decode(item)
		if !ok {
			return nil, &client.UnexpectedReplyError{API: MethodGet.API, Method: MethodGet.Name, What: "a row lacks a name, protocol, policy, limit or schedule"}
		}

		limits = append(limits, l)
	}

	return limits, nil
}

// Find returns one principal's limit for protocol, and false when DSM lists
// no row for that service.
func Find(ctx context.Context, c *client.Client, ownerType, name, protocol string) (Limit, bool, error) {
	limits, err := Get(ctx, c, ownerType, name)
	if err != nil {
		return Limit{}, false, err
	}

	for _, l := range limits {
		if l.Protocol == protocol && l.Name == name {
			return l, true, nil
		}
	}

	return Limit{}, false, nil
}

func decode(item dsm.Object) (Limit, bool) {
	name, owner, protocol, policy, schedule := item.String("name"), item.String("owner_type"), item.String("protocol"), item.String("policy"), item.String("schedule_plan")
	up1, down1, up2, down2 := item.Int("upload_limit_1"), item.Int("download_limit_1"), item.Int("upload_limit_2"), item.Int("download_limit_2")

	for _, s := range []*string{name, owner, protocol, policy, schedule} {
		if s == nil {
			return Limit{}, false
		}
	}

	for _, n := range []*int64{up1, down1, up2, down2} {
		if n == nil {
			return Limit{}, false
		}
	}

	return Limit{
		Name: *name, OwnerType: *owner, Protocol: *protocol, Policy: *policy,
		Upload: *up1, Download: *down1, CustomUpload: *up2, CustomDownload: *down2,
		Schedule: *schedule,
	}, true
}

// RowRefusedError is a set DSM answered with success while it reported, for
// the row, that it stored nothing.
type RowRefusedError struct {
	Name, Protocol string
}

func (e *RowRefusedError) Error() string {
	return "SYNO.Core.BandwidthControl set: DSM did not store the limit of " + e.Name + " for " + e.Protocol +
		" (a principal it does not have, or a value it does not accept)"
}

// SafeError marks the message as free of secrets: it holds names only.
func (e *RowRefusedError) SafeError() {}

// Set writes one limit: every key of the row, as DSM reads it back.
func Set(ctx context.Context, c *client.Client, l Limit) error {
	row := map[string]any{
		"name":             l.Name,
		"owner_type":       l.OwnerType,
		"protocol":         l.Protocol,
		"policy":           l.Policy,
		"upload_limit_1":   l.Upload,
		"download_limit_1": l.Download,
		"upload_limit_2":   l.CustomUpload,
		"download_limit_2": l.CustomDownload,
		"schedule_plan":    l.Schedule,
	}

	var data struct {
		Results []json.RawMessage `json:"results"`
	}

	// DSM keeps every principal's limits in one store, and loses one of two
	// overlapping sets.
	unlock := dsm.Serialize(c, api)
	defer unlock()

	if err := c.Call(ctx, MethodSet, client.Params{"bandwidths": []map[string]any{row}}, &data); err != nil {
		return err
	}

	if len(data.Results) != 1 {
		return &client.UnexpectedReplyError{API: MethodSet.API, Method: MethodSet.Name, What: "the reply does not hold one result per row"}
	}

	var ok bool
	if err := json.Unmarshal(data.Results[0], &ok); err != nil {
		return &client.UnexpectedReplyError{API: MethodSet.API, Method: MethodSet.Name, What: "a result is not a boolean"}
	}

	if !ok {
		return &RowRefusedError{Name: l.Name, Protocol: l.Protocol}
	}

	return nil
}

// Service is one service's own speed-limit switch.
type Service struct {
	Policy   string
	Schedule string
}

// LockProtocol serialises changes to a service's switch, from the read that
// decides them to the read-back, until the returned function is called.
func LockProtocol(c *client.Client, protocol string) (unlock func()) {
	return dsm.Serialize(c, protocolAPI+":"+protocol)
}

// ProtocolGet reads a service's switch.
func ProtocolGet(ctx context.Context, c *client.Client, protocol string) (Service, error) {
	var data dsm.Object
	if err := c.Call(ctx, MethodProtocolGet, client.Params{"protocol": protocol}, &data); err != nil {
		return Service{}, err
	}

	policy, schedule, got := data.String("policy"), data.String("schedule_plan"), data.String("protocol")
	if policy == nil || schedule == nil || got == nil || *got != protocol {
		return Service{}, &client.UnexpectedReplyError{API: MethodProtocolGet.API, Method: MethodProtocolGet.Name, What: "the reply lacks the protocol, policy or schedule"}
	}

	return Service{Policy: *policy, Schedule: *schedule}, nil
}

// ProtocolSet writes a service's switch.
func ProtocolSet(ctx context.Context, c *client.Client, protocol string, s Service) error {
	return c.Call(ctx, MethodProtocolSet, client.Params{"protocol": protocol, "policy": s.Policy, "schedule_plan": s.Schedule}, nil)
}
