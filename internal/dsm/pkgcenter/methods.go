// Package pkgcenter is Package Center: SYNO.Core.Package and its sub-APIs.
// It installs packages from Synology's catalogue, starts, stops and
// uninstalls them, and reads and writes Package Center's settings.
package pkgcenter

import (
	"time"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

const (
	apiPackage      = "SYNO.Core.Package"
	apiServer       = "SYNO.Core.Package.Server"
	apiInstallation = "SYNO.Core.Package.Installation"
	apiControl      = "SYNO.Core.Package.Control"
	apiUninstall    = "SYNO.Core.Package.Uninstallation"
	apiEula         = "SYNO.Core.Package.Eula"
	apiSetting      = "SYNO.Core.Package.Setting"
)

// AllowClass is the write allow-list class package writes are checked
// against: a package id cannot carry the write prefix.
const AllowClass = "package"

// Codes DSM answers on the Package Center APIs.
const (
	// CodeSystem answers a call DSM failed for a reason of its own, such as
	// Setting.Volume get while no default volume is set.
	CodeSystem = 4501
	// CodeNoVolume answers an install while DSM has no volume Package Center
	// can use. DSM 7.4.1 also answers it to every attempt to set a default
	// volume on a Virtual DSM whose only volume packages are installed on.
	CodeNoVolume = 4502
	// CodeTimeout answers an operation DSM gave up waiting for.
	CodeTimeout = 4507
	// CodeBusy answers an operation while Package Center runs another.
	CodeBusy = 4530
	// CodeInstalled answers an install of a package that is installed.
	CodeInstalled = 4544
	// CodeNotInstalled answers get, and the operations, for a package that
	// is not installed.
	CodeNotInstalled = 4545
	// CodeDependents answers an operation that other packages depend on.
	CodeDependents = 4552
	// CodeNotFeasible answers feasibility_check when DSM refuses the
	// operation (a hard check) or asks the user to confirm it (a soft one).
	CodeNotFeasible = 4556
	// CodeUninstallFailed answers an uninstall DSM could not finish.
	CodeUninstallFailed = 4560
	// CodeStartFailed and CodeStopFailed answer a start or stop the
	// package's own script failed.
	CodeStartFailed = 4580
	CodeStopFailed  = 4581
	// CodeDependenciesStopped answers a start of a package whose
	// dependencies are not running.
	CodeDependenciesStopped = 4584
)

// codes are the meanings Package Center's UI gives its codes.
var codes = map[int]string{
	4500:                    "system error",
	CodeSystem:              "system error",
	CodeNoVolume:            "no volume is ready for packages",
	4503:                    "a volume is being created",
	4504:                    "the system partition is full",
	CodeTimeout:             "the operation timed out",
	4520:                    "not enough space on the volume",
	4521:                    "not a package file",
	4522:                    "the package is broken",
	4523:                    "the package needs a newer DSM",
	4524:                    "the package conflicts with an installed package",
	4527:                    "the package's port is in use",
	4528:                    "the package does not support this platform",
	4529:                    "the package cannot be upgraded",
	CodeBusy:                "Package Center is busy with another operation",
	4531:                    "the package is not published by Synology",
	4532:                    "the package's publisher is unknown",
	4533:                    "the package's signing certificate expired",
	4534:                    "the package's signing certificate was revoked",
	4535:                    "the package is broken",
	4537:                    "the package needs an older DSM",
	4538:                    "the package needs a newer DSM",
	4540:                    "installation failed",
	4541:                    "upgrade failed",
	4543:                    "not a package file",
	CodeInstalled:           "the package is already installed",
	CodeNotInstalled:        "the package is not installed or not available",
	4547:                    "other packages depend on this one",
	4548:                    "the package version is below the limit",
	4549:                    "the package dependencies form a cycle",
	4550:                    "installation failed",
	4551:                    "repair failed",
	CodeDependents:          "other packages depend on this one",
	CodeNotFeasible:         "DSM's feasibility check refused the operation",
	CodeUninstallFailed:     "uninstall failed",
	4570:                    "invalid serial number",
	4571:                    "the package needs a Synology account sign-in",
	CodeStartFailed:         "the package failed to start",
	CodeStopFailed:          "the package failed to stop",
	CodeDependenciesStopped: "the package's dependencies are not running",
}

// CodeMeaning returns what Package Center's UI says a code means, or
// "unknown error".
func CodeMeaning(code int) string {
	if meaning, ok := codes[code]; ok {
		return meaning
	}

	return "unknown error"
}

// allowed admits writes only to packages in the write allow-list.
func allowed(param string) []client.Check {
	return []client.Check{{Param: param, Is: client.IsAllowed, Class: AllowClass}}
}

// Long operations answer only when DSM is done, or after a long while.
const (
	installTimeout = 10 * time.Minute
	actionTimeout  = 15 * time.Minute
	queueTimeout   = 5 * time.Minute
)

// The methods. Every call is a POST with JSON parameters.
//
// Package list v2 answers every installed package with the additional fields
// asked for, and a total. Server list v2 answers Synology's catalogue
// ({packages, beta_packages, categories, banners}), which DSM fetches from
// Synology. Installation get_queue answers the packages an install brings,
// dependencies first; check v2 answers whether Package Center is busy and the
// volumes it can install on. install with blqinst answers a task id, and
// DSM then downloads and installs the package by itself; status answers
// {finished} for a task, also an unknown one. Package get_queue answers the
// steps an operation on installed packages takes, which may touch other
// packages. feasibility_check answers success or CodeNotFeasible; it is
// treated as a write (guarded, never re-sent) because it was never seen to
// be harmless. Control start and stop and Uninstallation uninstall answer
// when DSM is done. Eula check answers {has_eula, content, content_hash}.
// Setting get answers Package Center's settings; set stores the keys it is
// sent, keeps the others, and answers enable_dsm, enable_email and
// update_channel back ("stable" even while get reports update_channel true).
// Package Center sends an automatic-update policy's three keys together; with
// enable_autoupdate false, DSM keeps autoupdateimportant as it was.
var (
	MethodList = client.Method{
		API: apiPackage, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes,
		KeyedShapes: []string{"packages.additional.dependent_packages"},
	}
	MethodSteps = client.Method{API: apiPackage, Name: "get_queue", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes, Timeout: queueTimeout}
	MethodCheck = client.Method{
		API: apiPackage, Name: "feasibility_check", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: []client.Check{{Param: "packages", At: "[]", Is: client.IsAllowed, Class: AllowClass}},
	}
	MethodCatalog = client.Method{
		API: apiServer, Name: "list", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes,
		KeyedShapes: []string{
			"packages.deppkgs", "packages.conflictpkgs", "packages.breakpkgs", "packages.replacepkgs", "packages.replaceforcepkgs",
			"beta_packages.deppkgs", "beta_packages.conflictpkgs", "beta_packages.breakpkgs", "beta_packages.replacepkgs", "beta_packages.replaceforcepkgs",
		},
	}
	MethodInstallQueue = client.Method{API: apiInstallation, Name: "get_queue", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes, Timeout: queueTimeout}
	MethodInstallCheck = client.Method{API: apiInstallation, Name: "check", Versions: []int{2}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodInstall      = client.Method{
		API: apiInstallation, Name: "install", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes,
		Checks: allowed("name"), Timeout: installTimeout,
	}
	MethodStatus    = client.Method{API: apiInstallation, Name: "status", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodStart     = client.Method{API: apiControl, Name: "start", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Checks: allowed("id"), Timeout: actionTimeout}
	MethodStop      = client.Method{API: apiControl, Name: "stop", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Checks: allowed("id"), Timeout: actionTimeout}
	MethodUninstall = client.Method{API: apiUninstall, Name: "uninstall", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Checks: allowed("id"), Timeout: actionTimeout}
	MethodEula      = client.Method{API: apiEula, Name: "check", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}

	MethodSettings    = client.Method{API: apiSetting, Name: "get", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindRead, Codes: codes}
	MethodSetSettings = client.Method{API: apiSetting, Name: "set", Versions: []int{1}, Format: client.FormatJSON, Kind: client.KindWrite, Codes: codes, Settings: true, Timeout: queueTimeout}
)

// Methods lists every method the family calls.
var Methods = []client.Method{
	MethodList, MethodSteps, MethodCheck, MethodCatalog, MethodInstallQueue, MethodInstallCheck, MethodInstall, MethodStatus,
	MethodStart, MethodStop, MethodUninstall, MethodEula, MethodSettings, MethodSetSettings,
}
