// Package universalsearch is the Universal Search package's indexed folders
// (SYNO.Finder.FileIndexing.Folder) and settings (SYNO.Finder.Settings).
package universalsearch

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiFolder   = "SYNO.Finder.FileIndexing.Folder"
	apiSettings = "SYNO.Finder.Settings"
)

// Codes DSM answers.
const (
	// CodeFolderExists answers an add of a folder Universal Search indexes
	// already.
	CodeFolderExists = 901
	// CodeFolderNotIndexed answers a delete of a folder it does not index.
	CodeFolderNotIndexed = 502
)

var folderCodes = map[int]string{
	CodeFolderExists:     "Universal Search indexes this folder already",
	CodeFolderNotIndexed: "Universal Search does not index this folder",
}

// pathCheck admits writes to folders inside a prefixed shared folder only.
var pathCheck = []client.Check{{Param: "folder", At: "[].path", Is: client.IsNASPath, Depth: 2}}

// The methods. Folder list answers {folder: [{path, name, document, audio,
// video, photo, privileged, plugin, owner, group, additional}], offset,
// total}; add takes {folder: [{path, name, photo, audio, video, document,
// privileged}]} and starts indexing; set takes the same, path naming the
// folder, with the privileged flag, owner and group the folder has, as DSM's
// form sends them; delete takes {path: [...]}. Paths are NAS paths, /share/folder.
// Settings get answers the search engine's settings; set takes the user
// settings as one data object.
var (
	MethodFolderList   = client.Method{API: apiFolder, Name: "list", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodFolderAdd    = client.Method{API: apiFolder, Name: "add", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Checks: pathCheck, Codes: folderCodes}
	MethodFolderSet    = client.Method{API: apiFolder, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Checks: pathCheck, Codes: folderCodes}
	MethodFolderDelete = client.Method{
		API: apiFolder, Name: "delete", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: folderCodes,
		Checks: []client.Check{{Param: "path", At: "[]", Is: client.IsNASPath, Depth: 2}},
	}

	MethodSettingsGet = client.Method{API: apiSettings, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSettingsSet = client.Method{API: apiSettings, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodFolderList, MethodFolderAdd, MethodFolderSet, MethodFolderDelete, MethodSettingsGet, MethodSettingsSet}
