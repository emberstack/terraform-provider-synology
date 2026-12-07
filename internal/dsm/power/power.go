package power

import (
	"context"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// IdleMinutes are the idle times DSM offers for disk hibernation; 0 never
// hibernates.
var IdleMinutes = []int64{0, 10, 15, 20, 30, 60, 120, 180, 240, 300}

// Recovery is the power recovery setting.
type Recovery struct {
	// RestorePower restarts DSM when power returns after a failure.
	RestorePower *bool
	// WakeOnLAN are the ports' Wake-on-LAN switches, on models that have
	// them: the provider does not manage them, but sends them back as they
	// are with every write, as DSM's form does.
	WakeOnLAN []WakeOnLAN
}

// WakeOnLAN is one port's Wake-on-LAN switch: Port is DSM's idx, 1 for the
// first LAN port.
type WakeOnLAN struct {
	Port    int64
	Enabled bool
}

// GetRecovery reads the power recovery setting.
func GetRecovery(ctx context.Context, c *client.Client) (Recovery, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodRecoveryGet, client.Params{}, &o); err != nil {
		return Recovery{}, err
	}

	r := Recovery{RestorePower: o.Bool("rc_power_config")}

	if raw, ok := o["wol"]; ok {
		items, err := dsm.DecodeArray(MethodRecoveryGet, raw)
		if err != nil {
			return Recovery{}, err
		}

		for _, w := range items {
			port, on := w.Int("idx"), w.Bool("enable")
			if port == nil || on == nil {
				return Recovery{}, &client.UnexpectedReplyError{API: apiRecovery, Method: MethodRecoveryGet.Name, What: "a Wake-on-LAN entry lacks its idx or enable"}
			}

			r.WakeOnLAN = append(r.WakeOnLAN, WakeOnLAN{Port: *port, Enabled: *on})
		}
	}

	return r, nil
}

// Hibernation is the disk hibernation setting group. A nil field is one DSM
// did not return, or one a write leaves as it is.
type Hibernation struct {
	// InternalIdle is the idle time in minutes before internal disks
	// hibernate; 0 never.
	InternalIdle *int64
	// USBIdle is the same for USB disks.
	USBIdle *int64
	// Log logs the disks' hibernation and wake-ups.
	Log *bool
}

// GetHibernation reads the disk hibernation settings.
func GetHibernation(ctx context.Context, c *client.Client) (Hibernation, error) {
	var o dsm.Object
	if err := c.Call(ctx, MethodHibernationGet, client.Params{}, &o); err != nil {
		return Hibernation{}, err
	}

	return Hibernation{InternalIdle: o.Int("internal_hd_idletime"), USBIdle: o.Int("usb_idletime"), Log: o.Bool("enable_log")}, nil
}
