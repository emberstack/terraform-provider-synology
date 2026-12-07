package configbackup

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Status is the automatic configuration backup's state. A nil field is one
// DSM did not return; the times and the failure code appear once a backup
// ran.
type Status struct {
	Enabled          *bool
	EncryptionMethod *string
	LastStatus       *string
	LastCheckTime    *int64
	LastSuccessTime  *int64
	FailReasonCode   *int64
}

// Get reads the backup's state. The account and password DSM returns are
// dropped here.
func Get(ctx context.Context, c *client.Client) (Status, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodGet, client.Params{}, &o); err != nil {
		return Status{}, err
	}

	return Status{
		Enabled:          o.Bool("enable"),
		EncryptionMethod: o.String("enc_method"),
		LastStatus:       o.String("last_status"),
		LastCheckTime:    o.Int("last_check_time"),
		LastSuccessTime:  o.Int("last_success_time"),
		FailReasonCode:   o.Int("fail_reason_code"),
	}, nil
}
