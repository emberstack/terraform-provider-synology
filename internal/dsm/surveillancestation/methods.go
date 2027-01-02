// Package surveillancestation is Surveillance Station's cameras,
// SYNO.SurveillanceStation.Camera, its time lapse tasks,
// SYNO.SurveillanceStation.TimeLapse, how it notifies of each event,
// SYNO.SurveillanceStation.Notification.Filter, its camera licence keys,
// SYNO.SurveillanceStation.License, and the count of its camera licences,
// read from SYNO.SurveillanceStation.Info.
package surveillancestation

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	cameraAPI    = "SYNO.SurveillanceStation.Camera"
	infoAPI      = "SYNO.SurveillanceStation.Info"
	licenseAPI   = "SYNO.SurveillanceStation.License"
	timeLapseAPI = "SYNO.SurveillanceStation.TimeLapse"

	notificationFilterAPI = "SYNO.SurveillanceStation.Notification.Filter"
)

// codeNoPrivilege is the code every API shares for an account that lacks a
// privilege. Surveillance Station answers it now and then for an account that
// has the privilege: to one read, or to every camera and time lapse call of a
// session while its other APIs serve that session. The family therefore
// reads again after a wait, and the last time in a fresh session, before it
// reports one.
const codeNoPrivilege = 105

// refusedMeaning is what codeNoPrivilege means on Surveillance Station's
// camera and licence APIs, and timeLapseRefusedMeaning on its time lapse API,
// where a create names a camera.
const (
	refusedMeaning = "Surveillance Station refused the session, as it does now and then for an account that has the permission; " +
		"run again, and check that the provider's account is an administrator if it persists"
	timeLapseRefusedMeaning = "Surveillance Station refused the request, as it does for a camera it does not have, and now and then " +
		"for a session it otherwise serves; run again, and check that the provider's account is an administrator if it persists"
)

// Codes Surveillance Station answers on the camera API.
const (
	// CodeExecuteFailed answers a Disable, Enable or Delete of an id
	// Surveillance Station does not have, and a Save with a field of view the
	// model does not have. Nothing is changed.
	CodeExecuteFailed = 400
	// CodeInsufficientLicense answers a create while no camera licence is
	// free.
	CodeInsufficientLicense = 403
	// CodeNotFound answers a Save of an id Surveillance Station does not
	// have.
	CodeNotFound = 418
	// CodeNameTaken answers a Save whose name another camera has, a deleted
	// camera that kept its recordings included. Nothing is created or
	// changed.
	CodeNameTaken = 420
	// CodeUnknownModel answers a create whose vendor or model Surveillance
	// Station's device pack does not have.
	CodeUnknownModel = 508
	// CodeUnknownChannel answers a Save with a channel the model does not
	// have.
	CodeUnknownChannel = 510
	// CodeUnsupportedStream answers a Save with a resolution, frame rate or
	// quality the model does not offer. Nothing of the Save is stored.
	CodeUnsupportedStream = 515
)

var cameraCodes = map[int]string{
	codeNoPrivilege:         refusedMeaning,
	CodeExecuteFailed:       "Surveillance Station could not carry out the request, such as for a camera it does not have or a field of view the model does not have",
	CodeInsufficientLicense: "no camera licence is free",
	CodeNotFound:            "Surveillance Station has no such camera",
	CodeNameTaken:           "another camera has the name",
	CodeUnknownModel:        "Surveillance Station's device pack does not have the vendor or model",
	CodeUnknownChannel:      "the model does not have the channel",
	CodeUnsupportedStream:   "the model does not offer the resolution, frame rate or quality",
}

// saveTimeout bounds one Save. Surveillance Station answers a create or a
// change of model only when it has tried to reach the camera, which for some
// vendors takes more than a minute while the camera does not answer.
const saveTimeout = 5 * time.Minute

// Guard checks of the camera writes. A camera is keyed by id; every id read is
// registered with the guard under the camera's name.
var cameraIDChecks = []client.Check{{Param: "idList", Is: client.IsSeenID}}

// The cameras, as Surveillance Station's own pages call them. List v9 with
// {blIncludeDeletedCam, privCamType 1, basic} answers {cameras} without a
// total: every camera, those deleted with their recordings kept included,
// each with id, newName, enabled, deleted and status. GetInfo v8 takes
// cameraIds, a list of ids joined by commas, and answers {cameras}, empty for
// an id Surveillance Station does not have; with camAppInfo it adds
// detailInfo, which holds what the Edit dialog shows: camName, camIP, camPort,
// camVendor, camModel, camUserName, connectionOverSSL, camChannel,
// camRtspProtocol, camFov, the recording stream (camResolution, camFps,
// camRecBitrateCtrl, camQuality as text, camRecCbrBitrate), camRecTime,
// camPreRecTime, camPostRecTime, the rotation (camIsRotByDate, camRotByDate,
// camIsRotBySpace, camRotBySpace), camSchedule as seven lists of 48 numbers,
// the triggers of the two custom recording modes (custom1DetectArr,
// custom1DIDetect, and the same for 2) and camFolder. It also holds the
// password, masked.
//
// Save v9 without an id creates a camera and answers {cameras: [the new
// camera, with its id]}. It needs userName and password, which may be empty,
// and answers 401 without either. It does not need the camera to answer: a
// camera that cannot be reached is stored all the same. With an id it changes the
// parameters sent and leaves the others, and renames in place (newName), which
// renames the recording folder too. A change of vendor or model puts the
// field of view, the stream, the protocol and the custom triggers back to the
// model's defaults, and a change of the field of view (fov, such as "16:9",
// for a model that offers a choice; it decides the resolutions offered) the
// stream to those of the field of view. The parameters are newName, ip, port,
// vendor, model, userName, password, connectionOverSSL, channel, rtspProtocol,
// fov, stream1 {resolution, fps,
// bitrateCtrl, constantBitrate, quality}, recordTime, preRecordTime,
// postRecordTime, enableRecordingKeepDays, recordingKeepDays,
// enableRecordingKeepSize, recordingKeepSize, recordSchedule (336 characters,
// one per half hour, Sunday first) and the custom triggers. constantBitrate
// must be a number: sent as text it is stored as 0. Surveillance Station
// checks the licences, the name, the model and the stream before it stores
// anything, and takes any number as rtspProtocol.
//
// Disable and Enable take idList and answer without data. Delete takes idList,
// keepRecording and blIncludeDeletedCam. With keepRecording, the camera stays
// as a deleted camera (status 2) that holds its recordings and its name;
// without it, and with blIncludeDeletedCam, the camera, deleted or not, goes
// with its recordings.
var (
	MethodCameraList = client.Method{
		API: cameraAPI, Name: "List", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindRead, Codes: cameraCodes,
	}
	MethodCameraGetInfo = client.Method{
		API: cameraAPI, Name: "GetInfo", Versions: []int{8}, Format: client.FormatJSON, Kind: client.KindRead, Codes: cameraCodes,
	}

	MethodCameraCreate = client.Method{
		API: cameraAPI, Name: "Save", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: cameraCodes, Timeout: saveTimeout,
		Checks: []client.Check{{Param: "newName", Is: client.IsName}, {Param: "ip", Is: client.IsDocAddress}},
	}
	MethodCameraSet = client.Method{
		API: cameraAPI, Name: "Save", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: cameraCodes, Timeout: saveTimeout,
		Checks: []client.Check{
			{Param: "id", Is: client.IsSeenID},
			{Param: "newName", Is: client.IsName, Optional: true},
			{Param: "ip", Is: client.IsDocAddress, Optional: true},
		},
	}
	MethodCameraEnable = client.Method{
		API: cameraAPI, Name: "Enable", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: cameraCodes, Checks: cameraIDChecks,
	}
	MethodCameraDisable = client.Method{
		API: cameraAPI, Name: "Disable", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: cameraCodes, Checks: cameraIDChecks,
	}
	MethodCameraDelete = client.Method{
		API: cameraAPI, Name: "Delete", Versions: []int{9}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: cameraCodes, Checks: cameraIDChecks,
	}
)

// MethodInfo is Info GetInfo v8, which answers what Surveillance Station is
// and holds: among much else cameraNumber, the cameras that take a licence,
// and liscenseNumber, as Surveillance Station spells it, the licences it has.
var MethodInfo = client.Method{API: infoAPI, Name: "GetInfo", Versions: []int{8}, Format: client.FormatJSON, Kind: client.KindRead}

// Codes Surveillance Station answers on the time lapse API.
const (
	// CodeTimeLapseNotFound answers a SaveTask of an id Surveillance Station
	// does not have.
	CodeTimeLapseNotFound = 400
	// CodeTimeLapseRefused answers a DeleteTask of an id Surveillance Station
	// does not have, and a SaveTask of an existing task that names a camera.
	CodeTimeLapseRefused = 401
	// CodeTimeLapseNameTaken answers a SaveTask whose name another task has,
	// a deleted task that kept its recordings included. Nothing is created or
	// changed.
	CodeTimeLapseNameTaken = 419
)

var timeLapseCodes = map[int]string{
	codeNoPrivilege:        timeLapseRefusedMeaning,
	CodeTimeLapseNotFound:  "Surveillance Station has no such time lapse task",
	CodeTimeLapseRefused:   "Surveillance Station refused the request, such as for a time lapse task it does not have",
	CodeTimeLapseNameTaken: "another time lapse task has the name",
}

// The time lapse tasks, all v1, as Surveillance Station's own page calls
// them. ListTask answers {task, total}: every task, those deleted with their
// recordings kept included, each with id, name, cameraId, enabled, deleted,
// type (1 once over a time range, 2 on a schedule), schedule (336 characters,
// "1" for a half hour the task runs in, Sunday first), streamProfType,
// compressFactor, videoSmooth, trucateMinute as Surveillance Station spells
// it, blReduceTimeFactor with reducedCompType, reducedCompressFactor and
// detectMode (ids joined by commas), and the rotation (blLimitByDate,
// dayLimit, blLimitBySize, sizeLimitGB, blRotateFile).
//
// SaveTask without an id creates a task and answers {success}, which names no
// task: the list does, by the name, which Surveillance Station keeps unique.
// It takes name, cameraId, cameraName, type, enabled, schedule, recStartTime
// (epoch seconds), and the settings above with blCustomFolder and
// customFolder; sent less, it stores zeroes. A camera it does not have answers
// the shared code 105. With an id it changes the parameters sent and leaves
// the others, renames in place, and turns the task on or off; it refuses one
// that names a camera, so a task's camera cannot change. A SaveTask that names
// the type, as a create must, keeps the limit by days on whatever
// blLimitByDate it is sent. DeleteTask takes id
// and keepRec (0 or 1): with keepRec the task stays as a deleted task that
// holds its recordings and its name. Deleting a camera deletes none of its
// tasks.
var (
	MethodTimeLapseList = client.Method{
		API: timeLapseAPI, Name: "ListTask", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: timeLapseCodes,
	}

	MethodTimeLapseCreate = client.Method{
		API: timeLapseAPI, Name: "SaveTask", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: timeLapseCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}, {Param: "cameraId", Is: client.IsSeenID, Scope: cameraAPI}},
	}
	MethodTimeLapseSet = client.Method{
		API: timeLapseAPI, Name: "SaveTask", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: timeLapseCodes,
		Checks: []client.Check{{Param: "id", Is: client.IsSeenID}, {Param: "name", Is: client.IsName}},
	}
	MethodTimeLapseDelete = client.Method{
		API: timeLapseAPI, Name: "DeleteTask", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: timeLapseCodes,
		Checks: []client.Check{{Param: "id", Is: client.IsSeenID}},
	}
)

// How Surveillance Station notifies of each event (Notification > Rules), v1.
// Get answers {list}, one entry for every event this install lists, each with
// eventGroupType, eventType and filter: a bit for each way it notifies, 1 by
// e-mail, 2 by SMS, 4 by a push to its mobile application and 32 by a
// webhook. Set takes filters by event type, each type a parameter of its own,
// changes those and leaves the others; it answers without data, takes any
// bits, and ignores a type it does not list.
var (
	MethodNotificationFilterGet = client.Method{
		API: notificationFilterAPI, Name: "Get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead,
	}
	MethodNotificationFilterSet = client.Method{
		API: notificationFilterAPI, Name: "Set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
		KeyedParams: true,
	}
)

// Codes Surveillance Station answers on the licence API, with the numbers its
// own page gives them. None has been recorded: the page's code is all that
// shows when it answers each.
const (
	// CodeLicenseServerConnFailed answers a licence write while a recording
	// server Surveillance Station manages cannot be reached.
	CodeLicenseServerConnFailed = 406
	// CodeLicenseActivationServerUnreachable answers an AddKey while
	// Synology's activation server cannot be reached.
	CodeLicenseActivationServerUnreachable = 440
	// CodeLicenseActivationFailed answers an AddKey whose key Synology's
	// activation server refused, naming it in errors.activationInvalidList.
	CodeLicenseActivationFailed = 441
	// CodeLicenseActivationTLSFailed answers an AddKey while Surveillance
	// Station cannot verify the activation server's certificate.
	CodeLicenseActivationTLSFailed = 448
)

var licenseCodes = map[int]string{
	codeNoPrivilege:                        refusedMeaning,
	CodeLicenseServerConnFailed:            "a recording server Surveillance Station manages cannot be reached",
	CodeLicenseActivationServerUnreachable: "Synology's activation server cannot be reached",
	CodeLicenseActivationFailed:            "Synology's activation server refused the licence key",
	CodeLicenseActivationTLSFailed:         "Surveillance Station could not verify the certificate of Synology's activation server",
}

// licenseTimeout bounds one licence write: Surveillance Station answers only
// once Synology's activation server has.
const licenseTimeout = 2 * time.Minute

// The camera licences (Licence), v1, as Surveillance Station's own page calls
// them. They were recorded on Surveillance Station 9.3.0, when a real key was
// added, deleted and added again outside the tests. Load answers {license, license_num, key_total, key_used, key_max,
// localKeyTotal, and more}, where license holds every licence, each with id,
// key (in clear, in capitals), quota (the cameras it allows), install_date
// and expired_date (epoch seconds, 0 for none), isExpired, isMigrated and
// ownerDsId. The licences the model comes with are one entry, id 0, whose key
// is "default"; without a key, license is sometimes left out, and license_num
// counts that entry alone. AddKey and DeleteKey answer the same list, AddKey
// with activationErrorList, activationInvalidList and activationWarningList.
// A deleted licence's id is not given again.
//
// VerifyKey takes licenseList and serverId as AddKey does, and changes
// nothing: it answers {verify_key, keyInfo, blacklist}, where verify_key is
// how many cameras the keys allow (0 for a key that is not one), keyInfo holds
// the quota of each key, and blacklist names, joined by commas, keys activated
// more often than Synology allows. AddKey takes licenseList, a list of keys,
// and serverId, the recording server (0 for this one). The one AddKey sent
// without a VerifyKey first was answered 105, which Surveillance Station also
// answers now and then to a session it serves: whether it needs the
// verification is not known, and the page always sends one first, in the same
// session, as the family does. Surveillance Station activates the keys with
// Synology's activation server, which binds each to this NAS; a reply that
// names keys in activationErrorList did not add them. DeleteKey takes
// lic_list, licence ids joined by commas, and gives the keys back to the
// activation server. Surveillance Station's page tests the activation server
// (TestActivation) before a delete and warns that one it cannot reach keeps
// the key bound. The page encrypts licenseList; the provider sends it as it
// is, which Surveillance Station takes.
//
// Neither write names anything the acceptance tests' prefix can mark, so the
// write guard admits neither: both check for ids seen on prefixed objects,
// and no licence is ever registered with it. That check's refusal never
// quotes the value, which for AddKey is the key. No acceptance test adds or
// deletes a licence.
var (
	MethodLicenseList = client.Method{API: licenseAPI, Name: "Load", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	// MethodLicenseVerify changes nothing, but sends the key to Synology's
	// activation server: AddLicense runs the guard on the add before it.
	MethodLicenseVerify = client.Method{
		API: licenseAPI, Name: "VerifyKey", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: licenseCodes,
		Timeout: licenseTimeout,
	}

	MethodLicenseAdd = client.Method{
		API: licenseAPI, Name: "AddKey", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: licenseCodes,
		Timeout: licenseTimeout,
		Checks:  []client.Check{{Param: "licenseList", At: "[]", Is: client.IsSeenID}},
	}
	MethodLicenseDelete = client.Method{
		API: licenseAPI, Name: "DeleteKey", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: licenseCodes,
		Timeout: licenseTimeout,
		Checks:  []client.Check{{Param: "lic_list", Is: client.IsSeenID}},
	}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodInfo,
	MethodCameraList, MethodCameraGetInfo, MethodCameraCreate, MethodCameraSet, MethodCameraEnable, MethodCameraDisable, MethodCameraDelete,
	MethodLicenseList, MethodLicenseVerify, MethodLicenseAdd, MethodLicenseDelete,
	MethodTimeLapseList, MethodTimeLapseCreate, MethodTimeLapseSet, MethodTimeLapseDelete,
	MethodNotificationFilterGet, MethodNotificationFilterSet,
}
