// Package indexing is Control Panel > Indexing Service: the indexed media
// folders (SYNO.Core.MediaIndexing.IndexFolder), the indexing schedule
// (SYNO.Core.MediaIndexing.Scheduler) and the thumbnail quality
// (SYNO.Core.MediaIndexing.ThumbnailQuality).
package indexing

import (
	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiFolder    = "SYNO.Core.MediaIndexing.IndexFolder"
	apiScheduler = "SYNO.Core.MediaIndexing.Scheduler"
	apiThumbnail = "SYNO.Core.MediaIndexing.ThumbnailQuality"
)

// The methods. IndexFolder get answers {folders: [{name, path, types,
// default, exist}]}; set takes the whole list, {folders: [{name, path,
// types, default}]}, and DSM indexes what it lists. Scheduler get answers
// {mode, week: [7 bools, Sunday first], start: {hour}, duration,
// manual_action_by_user}; set takes the whole schedule, or {mode: "always"},
// after which DSM keeps and still answers the days and hours it had.
// ThumbnailQuality get answers {thumbnail_quality, packages}; set takes
// thumbnail_quality. Every set is a settings write; IndexFolder's paths must
// lie in a prefixed shared folder.
var (
	MethodFolderGet = client.Method{API: apiFolder, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodFolderSet = client.Method{
		API: apiFolder, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true,
		Checks: []client.Check{{Param: "folders", At: "[].path", Is: client.IsNASPath, Optional: true}},
	}

	MethodSchedulerGet = client.Method{API: apiScheduler, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodSchedulerSet = client.Method{API: apiScheduler, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}

	MethodThumbnailGet = client.Method{API: apiThumbnail, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead}
	MethodThumbnailSet = client.Method{API: apiThumbnail, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Settings: true}
)

// Methods lists every method the family calls.
var Methods = []client.Method{MethodFolderGet, MethodFolderSet, MethodSchedulerGet, MethodSchedulerSet, MethodThumbnailGet, MethodThumbnailSet}
