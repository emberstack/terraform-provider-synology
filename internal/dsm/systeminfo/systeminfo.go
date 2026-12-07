package systeminfo

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// The DSM release the provider is built and tested against: DSM 7.4.1-90080
// Update 2, whose replies are pinned in internal/dsm/testdata.
const (
	TestedVersion = "7.4.1"
	TestedBuild   = 90080
	TestedUpdate  = 2
)

// Info is what DSM reports about itself. Fields DSM did not return, or could
// not be read, are nil. Values that change on every read, such as the uptime
// and the clock, are left out.
type Info struct {
	Model *string
	// Firmware is the version as DSM reports it, such as
	// "DSM 7.4.1-90080 Update 2".
	Firmware *string
	// Version, Build and Update are read from Firmware: "7.4.1", 90080 and
	// 2. Update is 0 for a release without updates. All three are nil when
	// Firmware does not have that form.
	Version *string
	Build   *int64
	Update  *int64
	Serial  *string
	// TimeZone is DSM's time zone name, such as "Amsterdam".
	TimeZone *string
}

// Tested reports whether DSM runs the release the provider is tested against.
func (i Info) Tested() bool {
	return i.Version != nil && i.Build != nil && i.Update != nil &&
		*i.Version == TestedVersion && *i.Build == TestedBuild && *i.Update == TestedUpdate
}

// firmware is firmware_ver: "DSM <version>-<build>", then " Update <n>" once
// an update is installed.
var firmware = regexp.MustCompile(`^DSM (\d+(?:\.\d+)*)-(\d+)(?: Update (\d+))?$`)

// ParseFirmware reads a firmware_ver such as "DSM 7.4.1-90080 Update 2" into
// its version, build and update numbers; a release without updates has
// update 0. Surrounding white space is ignored; ok is false for any other
// form.
func ParseFirmware(s string) (version string, build, update int64, ok bool) {
	m := firmware.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return "", 0, 0, false
	}

	build, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return "", 0, 0, false
	}

	if m[3] != "" {
		if update, err = strconv.ParseInt(m[3], 10, 64); err != nil {
			return "", 0, 0, false
		}
	}

	return m[1], build, update, true
}

// Read returns what DSM reports about itself.
func Read(ctx context.Context, c *client.Client) (Info, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodInfo, nil, &data); err != nil {
		return Info{}, err
	}

	if data == nil {
		return Info{}, &client.UnexpectedReplyError{API: MethodInfo.API, Method: MethodInfo.Name, What: "the reply has no data"}
	}

	info := Info{
		Model:    data.String("model"),
		Firmware: data.String("firmware_ver"),
		Serial:   data.String("serial"),
		TimeZone: data.String("time_zone"),
	}

	if info.Firmware != nil {
		if version, build, update, ok := ParseFirmware(*info.Firmware); ok {
			info.Version, info.Build, info.Update = &version, &build, &update
		}
	}

	return info, nil
}
