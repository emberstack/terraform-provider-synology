// Package container is SYNO.Docker.Project: Container Manager projects, each
// a Docker Compose project in a folder of a shared folder.
package container

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const api = "SYNO.Docker.Project"

// Codes DSM answers on SYNO.Docker.Project.
const (
	// CodeFolderMissing answers a create whose share_path does not exist.
	CodeFolderMissing = 2100
	// CodeBusy answers every write to a project while DSM is building it,
	// delete, stop and update included. DSM did not act.
	CodeBusy = 2101
	// CodeNameTaken answers a create for a name another project has.
	CodeNameTaken = 2102
	// CodeFolderTaken answers a create in a folder another project uses.
	CodeFolderTaken = 2103
	// CodeNotFound answers get, log and the writes for an unknown id.
	CodeNotFound = 2104
	// CodeComposeMissing answers get for a project whose compose file is gone
	// from its folder; list still shows the project.
	CodeComposeMissing = 2105
	// CodeUpdateFailed answers an update DSM could not write, such as for a
	// project whose compose file is gone.
	CodeUpdateFailed = 2200
	// CodeBuildFailed answers a build that failed; log holds compose's output.
	CodeBuildFailed = 2201
	// CodeStartFailed answers a start of a project without containers, such
	// as one never built or whose first build failed. It leaves log as it
	// was.
	CodeStartFailed = 2202
	// CodeInvalidName answers a create whose name compose does not accept,
	// such as one with capital letters.
	CodeInvalidName = 2206
	// CodeNoLog answers log for a project DSM has run no action on, and
	// get_share_info for a path whose shared folder does not exist.
	CodeNoLog = 1202
)

var (
	readCodes = map[int]string{
		CodeNotFound:       "no such project",
		CodeComposeMissing: "the project's compose file is missing",
		CodeNoLog:          "no such log or shared folder",
	}
	createCodes = map[int]string{
		CodeFolderMissing: "the project folder does not exist",
		CodeNameTaken:     "a project with this name already exists",
		CodeFolderTaken:   "another project uses this folder",
		CodeInvalidName:   "the project name is not valid",
	}
	writeCodes = map[int]string{
		CodeBusy:         "DSM is building the project",
		CodeNotFound:     "no such project",
		CodeUpdateFailed: "DSM could not write the compose file, for example because it is missing",
		CodeBuildFailed:  "the build failed",
		CodeStartFailed:  "the project has no containers to start; it needs a build",
	}
)

// idCheck admits writes only to projects the client read with a name that has
// the write prefix.
var idCheck = []client.Check{{Param: "id", Is: client.IsSeenID}}

// Long methods answer only when Docker is done, which for a build includes
// pulling every image: they get their own per-attempt deadline.
const (
	buildTimeout  = 60 * time.Minute
	actionTimeout = 15 * time.Minute
)

// The methods. Every call is a POST with JSON parameters. list answers an
// object keyed by project id, without compose content; get adds the content,
// read from the compose file on every call, and the containers' docker
// inspect output. get_share_info reports the compose file a folder holds
// (compose.yaml before compose.yml, docker-compose.yml and
// docker-compose.yaml). create writes content to that file, or to
// compose.yaml when the folder has none, and does not build. update rewrites
// it and does not rebuild. build, start and stop run compose synchronously
// and answer {log}, ending in "Exit Code: N"; a build shows BUILDING while it
// runs; stop of a project without containers succeeds and changes nothing.
// delete removes the project, its containers and networks, also while
// running, and leaves the folder and compose file. log answers an action's
// output as a string.
var (
	MethodList = client.Method{
		API: api, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead,
		KeyedShapes: []string{""},
	}
	MethodGet = client.Method{
		API: api, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: readCodes,
		KeyedShapes: []string{"containers.NetworkSettings.Networks"},
	}
	MethodShareInfo = client.Method{API: api, Name: "get_share_info", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: readCodes}
	MethodLog       = client.Method{API: api, Name: "log", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: readCodes}

	MethodCreate = client.Method{
		API: api, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: createCodes,
		Checks:      []client.Check{{Param: "name", Is: client.IsName}, {Param: "share_path", Is: client.IsNASPath, Depth: 2}},
		KeyedShapes: []string{"containers.NetworkSettings.Networks"},
	}
	MethodUpdate = client.Method{
		API: api, Name: "update", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: writeCodes, Checks: idCheck,
		KeyedShapes: []string{"containers.NetworkSettings.Networks"},
	}
	MethodBuild  = client.Method{API: api, Name: "build", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: writeCodes, Checks: idCheck, Timeout: buildTimeout}
	MethodStart  = client.Method{API: api, Name: "start", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: writeCodes, Checks: idCheck, Timeout: actionTimeout}
	MethodStop   = client.Method{API: api, Name: "stop", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: writeCodes, Checks: idCheck, Timeout: actionTimeout}
	MethodDelete = client.Method{API: api, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: writeCodes, Checks: idCheck, Timeout: actionTimeout}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodList, MethodGet, MethodShareInfo, MethodLog, MethodCreate, MethodUpdate, MethodBuild, MethodStart, MethodStop, MethodDelete}
