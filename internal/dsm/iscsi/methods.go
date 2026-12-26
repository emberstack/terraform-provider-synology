// Package iscsi is SYNO.Core.ISCSI.LUN and SYNO.Core.ISCSI.Target: iSCSI LUNs,
// targets and which LUNs a target presents.
package iscsi

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	lunAPI    = "SYNO.Core.ISCSI.LUN"
	targetAPI = "SYNO.Core.ISCSI.Target"
)

// Codes DSM answers on SYNO.Core.ISCSI.LUN and SYNO.Core.ISCSI.Target. Each
// comment names the calls DSM was recorded answering with the code; the
// tables below give it the same meaning on the family's other writes. The
// codes for no space and for the two limits come from SAN Manager's own table.
const (
	// CodeNoSpace answers a LUN write the volume has no room for.
	CodeNoSpace = 18990002
	// CodeSizeRefused answers a LUN set whose new size DSM does not take,
	// such as a smaller one: LUNs only grow.
	CodeSizeRefused = 18990502
	// CodeLUNNotFound answers set and delete for an unknown uuid.
	CodeLUNNotFound = 18990531
	// CodeLUNNameTaken answers a LUN create for a name another LUN has.
	CodeLUNNameTaken = 18990538
	// CodeLUNLimit answers a LUN create beyond DSM's maximum.
	CodeLUNLimit = 18990541
	// CodeTargetLimit answers a target create beyond DSM's maximum.
	CodeTargetLimit = 18990542
	// CodeTargetRefused answers a target create DSM cannot use, such as one
	// without an IQN.
	CodeTargetRefused = 18990701
	// CodeTargetNotFound answers a target delete for an unknown id.
	CodeTargetNotFound = 18990722
	// CodeTargetNameTaken answers a target create for a name another target
	// has.
	CodeTargetNameTaken = 18990744
	// CodeIQNTaken answers a target create for an IQN another target has. A set
	// takes such an IQN.
	CodeIQNTaken = 18990745
)

var (
	lunCreateCodes = map[int]string{
		CodeNoSpace:      "the volume has no room for the LUN",
		CodeLUNNameTaken: "a LUN with this name already exists",
		CodeLUNLimit:     "DSM has as many LUNs as it supports",
	}
	lunWriteCodes = map[int]string{
		CodeNoSpace:      "the volume has no room for the LUN",
		CodeSizeRefused:  "DSM refused the size; a LUN only grows",
		CodeLUNNotFound:  "no such LUN",
		CodeLUNNameTaken: "a LUN with this name already exists",
	}
	targetCreateCodes = map[int]string{
		CodeTargetLimit:     "DSM has as many targets as it supports",
		CodeTargetRefused:   "DSM refused the target's settings",
		CodeTargetNameTaken: "a target with this name already exists",
		CodeIQNTaken:        "another target has this IQN",
	}
	targetWriteCodes = map[int]string{
		CodeTargetRefused:   "DSM refused the target's settings",
		CodeTargetNotFound:  "no such target",
		CodeTargetNameTaken: "a target with this name already exists",
		CodeLUNNotFound:     "no such LUN",
	}
)

// Guard checks: a LUN is written by its uuid, a target by its id, each seen
// on a read of an object whose name has the write prefix. Mapping writes name
// both.
var (
	lunCheck    = []client.Check{{Param: "uuid", Is: client.IsSeenID}}
	targetCheck = []client.Check{{Param: "target_id", Is: client.IsSeenID}}
	mapChecks   = []client.Check{
		{Param: "target_id", Is: client.IsSeenID},
		{Param: "lun_uuids", At: "[]", Is: client.IsSeenID, Scope: lunAPI},
	}
)

// LUN creation and deletion on a large or busy volume can take minutes.
const lunTimeout = 5 * time.Minute

// lunTypes are the LUN types list asks for, as SAN Manager does: all of them,
// so the list is complete.
var lunTypes = []string{"BLOCK", "FILE", "THIN", "ADV", "SINK", "CINDER", "CINDER_BLUN", "CINDER_BLUN_THICK", "BLUN", "BLUN_THICK", "BLUN_SINK", "BLUN_THICK_SINK"}

// The methods. LUN list, with types and additional fields, answers {luns};
// a deleted LUN stays listed with status "deleting" until DSM has removed
// it. LUN create takes name, description, location (a volume path), size in
// bytes, type and dev_attribs, and answers {lun_id, uuid}. LUN set takes the
// uuid and the fields to change (description, new_size), keeping the rest.
// LUN delete takes uuid "" and uuids, and also deletes a mapped LUN. Target
// list answers {targets}, CHAP passwords included in clear: the family never
// decodes them. Target create takes name, iqn (required) and the CHAP fields,
// and answers {target_id}; ids are reused after a delete. Target set takes
// target_id as a string and the fields to change. map_lun and unmap_lun take
// target_id and lun_uuids.
var (
	MethodLUNList   = client.Method{API: lunAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodLUNCreate = client.Method{
		API: lunAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: lunCreateCodes, Timeout: lunTimeout,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}
	MethodLUNSet    = client.Method{API: lunAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Codes: lunWriteCodes, Checks: lunCheck, Timeout: lunTimeout}
	MethodLUNDelete = client.Method{
		API: lunAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: lunWriteCodes, Timeout: lunTimeout,
		Checks: []client.Check{{Param: "uuids", At: "[]", Is: client.IsSeenID}},
	}

	MethodTargetList   = client.Method{API: targetAPI, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodTargetCreate = client.Method{
		API: targetAPI, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: targetCreateCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}
	MethodTargetSet      = client.Method{API: targetAPI, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Codes: targetWriteCodes, Checks: targetCheck}
	MethodTargetDelete   = client.Method{API: targetAPI, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: targetWriteCodes, Checks: targetCheck}
	MethodTargetMapLUN   = client.Method{API: targetAPI, Name: "map_lun", Versions: []int{1}, Format: client.FormatJSON, Codes: targetWriteCodes, Checks: mapChecks}
	MethodTargetUnmapLUN = client.Method{API: targetAPI, Name: "unmap_lun", Versions: []int{1}, Format: client.FormatJSON, Codes: targetWriteCodes, Checks: mapChecks}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodLUNList, MethodLUNCreate, MethodLUNSet, MethodLUNDelete,
	MethodTargetList, MethodTargetCreate, MethodTargetSet, MethodTargetDelete, MethodTargetMapLUN, MethodTargetUnmapLUN,
}
