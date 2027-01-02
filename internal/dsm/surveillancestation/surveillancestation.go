package surveillancestation

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Licenses are Surveillance Station's camera licences.
type Licenses struct {
	// Total is how many cameras the licences allow, the ones the model comes
	// with included.
	Total int64
	// Used is how many cameras take one.
	Used int64
}

// Free is how many more cameras can be added.
func (l Licenses) Free() int64 {
	return max(l.Total-l.Used, 0)
}

// ReadLicenses reads how many camera licences Surveillance Station has and
// uses.
func ReadLicenses(ctx context.Context, c *client.Client) (Licenses, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodInfo, client.Params{}, &data); err != nil {
		return Licenses{}, err
	}

	total, used := data.Int("liscenseNumber"), data.Int("cameraNumber")
	if total == nil || used == nil {
		return Licenses{}, &client.UnexpectedReplyError{API: MethodInfo.API, Method: MethodInfo.Name, What: "the reply lacks liscenseNumber or cameraNumber"}
	}

	return Licenses{Total: *total, Used: *used}, nil
}
