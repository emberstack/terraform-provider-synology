// Package container is Container Manager: projects (SYNO.Docker.Project), each
// a Docker Compose project in a folder of a shared folder, and Docker's
// networks, containers, registry entries and images (SYNO.Docker.Network,
// .Container, .Registry and .Image).
package container

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// The APIs. Every method is version 1, with JSON parameters.
const (
	api          = "SYNO.Docker.Project"
	apiNetwork   = "SYNO.Docker.Network"
	apiContainer = "SYNO.Docker.Container"
	apiRegistry  = "SYNO.Docker.Registry"
	apiImage     = "SYNO.Docker.Image"
	// apiPolling lists DSM's background tasks; Container Manager's UI reads
	// the running pulls from it.
	apiPolling = "SYNO.Entry.Request.Polling"
)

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
	// CodeNoLog answers log for a project DSM has run no action on.
	CodeNoLog = 1202
	// CodeShareMissing answers get_share_info for a path whose shared folder
	// does not exist: the same code as CodeNoLog.
	CodeShareMissing = 1202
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

// The methods of SYNO.Docker.Project. Every call is a POST with JSON parameters. list answers an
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

// Codes DSM answers on SYNO.Docker.Network.
const (
	// CodeNetworkExists answers a create for a name another network has.
	CodeNetworkExists = 1800
	// CodeNetworkMembership answers a set DSM could not apply to every
	// container.
	CodeNetworkMembership = 1801
	// CodeNetworkCreateFailed answers a create Docker refused.
	CodeNetworkCreateFailed = 1802
	// CodeNetworkOverlap answers a create whose subnet overlaps another
	// network's, an identical one included.
	CodeNetworkOverlap = 1809
)

// CodeGone answers a container's start, stop, restart and signal for a name no
// container has, and an image's pull_status for a task DSM forgot. It is the
// code every API uses for "busy", so the client treats it as an unknown outcome
// and the provider decides from a list.
const CodeGone = 117

// Codes DSM answers on SYNO.Docker.Registry.
const (
	// CodeRegistryFailed answers a create for a name another entry has, and
	// other writes DSM's registry manager refused.
	CodeRegistryFailed = 1051
)

// Codes DSM answers on SYNO.Docker.Image.
const (
	// CodeImageUnknown answers get for an image DSM does not have.
	CodeImageUnknown = 1202
	// CodeImageDeleteFailed answers a delete Docker refused: of an image a
	// container uses, or of a tag DSM does not have.
	CodeImageDeleteFailed = 1004
)

var (
	networkCodes = map[int]string{
		CodeNetworkExists:       "a network with this name already exists",
		CodeNetworkMembership:   "DSM could not connect or disconnect every container",
		CodeNetworkCreateFailed: "Docker could not create the network",
		1803:                    "another network has this IPv4 subnet",
		1804:                    "another network has this IPv6 subnet",
		1805:                    "another network has this IPv4 gateway",
		1806:                    "another network has this IPv6 gateway",
		1807:                    "the IPv4 gateway is outside the subnet",
		1808:                    "the IPv6 gateway is outside the subnet",
		CodeNetworkOverlap:      "the subnet overlaps another network's",
		1810:                    "no such network",
	}
	containerCodes = map[int]string{
		1003: "Docker's API helper failed",
		1004: "Docker's API failed",
		1301: "no such container",
	}
	registryCodes = map[int]string{
		1050:               "DSM could not read its registries",
		CodeRegistryFailed: "DSM's registry manager refused the change, for example because another entry has this name",
		1052:               "the registry could not be reached",
		1053:               "the registry answered unexpectedly",
	}
	imageCodes = map[int]string{
		1052:                  "the registry could not be reached",
		1053:                  "the registry answered unexpectedly",
		CodeImageUnknown:      "no such image",
		CodeImageDeleteFailed: "Docker refused, for example because a container uses the image or it does not exist",
		1400:                  "a container uses the image",
		1401:                  "no such image",
		3320:                  "not enough space on the volume Container Manager uses",
	}
)

// containerTimeout bounds a start, stop or restart: Docker waits for a
// container's process to stop before answering.
const containerTimeout = 5 * time.Minute

// The methods of the other APIs. Network list answers {network: [...]} without
// a total; create answers no data and ignores subnet and ip range unless
// gateway is set too, allocating a subnet itself; set takes the complete
// member list; remove answers success with the networks it could not remove in
// failed.
// Container list answers every container, compose-made ones included. The
// UI's other methods (Network update_bip, Registry using and mirrors, Image
// prune and upgrade, Container create, set and delete, Docker.Migrate) change
// Docker as a whole or are not used, and are not declared, so the client
// cannot send them.
var (
	MethodNetworkList = client.Method{API: apiNetwork, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: networkCodes}
	// MethodNetworkCreate admits, under the write guard, only a network
	// with a subnet and gateway in the documentation ranges: without them,
	// Docker would pick a subnet on the test DSM.
	MethodNetworkCreate = client.Method{
		API: apiNetwork, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: networkCodes,
		Checks: []client.Check{
			{Param: "name", Is: client.IsName},
			{Param: "subnet", Is: client.IsDocAddress},
			{Param: "iprange", Is: client.IsDocAddress, Optional: true},
			{Param: "gateway", Is: client.IsDocAddress},
			{Param: "ipv6_subnet", Is: client.IsDocAddress, Optional: true},
			{Param: "ipv6_iprange", Is: client.IsDocAddress, Optional: true},
			{Param: "ipv6_gateway", Is: client.IsDocAddress, Optional: true},
		},
	}
	MethodNetworkSet = client.Method{
		API: apiNetwork, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Codes: networkCodes,
		Checks: []client.Check{{Param: "networkName", Is: client.IsName}, {Param: "containers", At: "[]", Is: client.IsName, Optional: true}},
	}
	MethodNetworkRemove = client.Method{
		API: apiNetwork, Name: "remove", Versions: []int{1}, Format: client.FormatJSON, Codes: networkCodes,
		Checks: []client.Check{{Param: "networks", At: "[].name", Is: client.IsName}},
	}

	MethodContainerList = client.Method{
		API: apiContainer, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: containerCodes,
		KeyedShapes: []string{"containers.Labels", "containers.NetworkSettings.Networks"},
	}
	MethodContainerStart   = containerWrite("start")
	MethodContainerStop    = containerWrite("stop")
	MethodContainerRestart = containerWrite("restart")
	MethodContainerSignal  = containerWrite("signal")

	MethodRegistryGet    = client.Method{API: apiRegistry, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: registryCodes}
	MethodRegistryCreate = client.Method{
		API: apiRegistry, Name: "create", Versions: []int{1}, Format: client.FormatJSON, Codes: registryCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}
	MethodRegistrySet = client.Method{
		API: apiRegistry, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Codes: registryCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}, {Param: "oldname", Is: client.IsName}},
	}
	MethodRegistryDelete = client.Method{
		API: apiRegistry, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: registryCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}},
	}

	MethodImageList = client.Method{API: apiImage, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: imageCodes}
	MethodImageGet  = client.Method{API: apiImage, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: imageCodes}
	// MethodImagePullStart admits, under the write guard, only repositories
	// in the image allow-list: an image's name can never carry the prefix.
	MethodImagePullStart = client.Method{
		API: apiImage, Name: "pull_start", Versions: []int{1}, Format: client.FormatJSON, Codes: imageCodes,
		Checks: []client.Check{{Param: "repository", Is: client.IsAllowed, Class: "image"}},
	}
	// MethodImagePullStatus reads a pull's progress; it changes nothing.
	MethodImagePullStatus = client.Method{API: apiImage, Name: "pull_status", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: imageCodes}
	// MethodPullTasks lists the pull tasks DSM still holds, as the UI does:
	// {admin: [task ids]}, and {admin: null} without any. The UI also reads
	// a reply without data or without the admin list as none.
	MethodPullTasks   = client.Method{API: apiPolling, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodImageDelete = client.Method{
		API: apiImage, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Codes: imageCodes,
		Checks:      []client.Check{{Param: "images", At: "[].repository", Is: client.IsAllowed, Class: "image"}},
		KeyedShapes: []string{"image_objects", "image_objects.*"},
	}
)

func containerWrite(name string) client.Method {
	return client.Method{
		API: apiContainer, Name: name, Versions: []int{1}, Format: client.FormatJSON, Codes: containerCodes,
		Checks: []client.Check{{Param: "name", Is: client.IsName}}, Timeout: containerTimeout,
	}
}

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodList, MethodGet, MethodShareInfo, MethodLog, MethodCreate, MethodUpdate, MethodBuild, MethodStart, MethodStop, MethodDelete,
	MethodNetworkList, MethodNetworkCreate, MethodNetworkSet, MethodNetworkRemove,
	MethodContainerList, MethodContainerStart, MethodContainerStop, MethodContainerRestart, MethodContainerSignal,
	MethodRegistryGet, MethodRegistryCreate, MethodRegistrySet, MethodRegistryDelete,
	MethodImageList, MethodImageGet, MethodImagePullStart, MethodImagePullStatus, MethodImageDelete, MethodPullTasks,
}
