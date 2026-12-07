package fileservice

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
)

var haInterface = regexp.MustCompile(`^ha[0-9]+$`)

// passivePort reads one end of DSM's stored passive range, "low:high".
func passivePort(o dsm.Object, end int) attr.Value {
	s := o.String("custom_port")
	if s == nil {
		return types.Int64Null()
	}

	parts := strings.Split(*s, ":")
	if len(parts) != 2 {
		return types.Int64Null()
	}

	n, err := strconv.ParseInt(parts[end], 10, 64)
	if err != nil {
		return types.Int64Null()
	}

	return types.Int64Value(n)
}

func passiveField(name string, end int, desc string) field {
	return field{
		name: name, part: 0, attr: int64Attr(desc, true),
		decode: func(o dsm.Object) attr.Value { return passivePort(o, end) },
		// Both ends are configured together (validate), so either writes
		// the whole range.
		encode: func(_ attr.Value, want values) map[string]any {
			lo, _ := want["passive_port_min"].(types.Int64)
			hi, _ := want["passive_port_max"].(types.Int64)

			return map[string]any{"custom_port": fmt.Sprintf("%d:%d", lo.ValueInt64(), hi.ValueInt64())}
		},
		check: portCheck,
	}
}

var ftpSpec = &spec{
	typeName: "fileservice_ftp",
	group:    "ftp",
	kind:     "FTP service",
	description: "The FTP and FTPS service (Control Panel > File Services > FTP), with its connection limits. Who may use FTP " +
		"and where they are confined is `synology_fileservice_ftp_security` and `synology_fileservice_ftp_chroot_rules`; SFTP " +
		"is `synology_fileservice_sftp`. The bandwidth schedule is not managed.",
	lock:   dsmfileservice.APIFTP,
	budget: serviceBudget,
	parts:  []part{{group: dsmfileservice.FTP, always: []string{"enable_ftp", "enable_ftps"}}},
	fields: []field{
		boolField("enabled", 0, "enable_ftp", "Whether plain FTP runs."),
		boolField("ftps_enabled", 0, "enable_ftps", "Whether FTPS (FTP over TLS) runs."),
		func() field {
			f := intField("port", 0, "portnum", "The FTP control port, 1 to 65535; not DSM's web ports, nor inside the passive range.", 1, 65535)
			f.check = portCheck

			return f
		}(),
		intField("idle_timeout", 0, "timeout", "Seconds an idle connection stays open, 1 to 7200.", 1, 7200),
		boolField("custom_passive_ports", 0, "custom_port_range", "Whether passive connections use `passive_port_min` to `passive_port_max` instead of DSM's default range."),
		passiveField("passive_port_min", 0, "The first passive port. Set with `passive_port_max`; DSM keeps the range also while `custom_passive_ports` is false."),
		passiveField("passive_port_max", 1, "The last passive port, not below `passive_port_min`."),
		boolField("external_ip_enabled", 0, "use_ext_ip", "Whether DSM answers PASV with `external_ip` instead of its own address."),
		stringField("external_ip", 0, "ext_ip", "The address DSM reports in passive mode while `external_ip_enabled` is true: an IPv4 address, "+
			"`default` for the WAN address DSM detects, or an HA interface such as `ha0`. Empty while DSM has none; DSM refuses to set it "+
			"empty, so turn `external_ip_enabled` off instead.", func(s string) string {
			if s == "" {
				return "DSM refuses an empty external address; set external_ip_enabled = false instead."
			}

			if s == "default" || haInterface.MatchString(s) {
				return ""
			}

			return ipv4Check(s)
		}),
		boolField("fxp", 0, "enable_fxp", "Whether FXP (server-to-server transfers) is allowed."),
		boolField("ascii_mode", 0, "enable_ascii", "Whether ASCII transfer mode is supported."),
		enumField("utf8_mode", 0, "utf8_mode", "UTF-8 file names: off, negotiated with the client, or forced.",
			option{"disabled", 0}, option{"auto", 1}, option{"forced", 2}),
		enumField("modify_time_standard", 0, "modify_time_std", "The time zone of file times DSM reports (MDTM).",
			option{"utc", "utc"}, option{"local", "local"}),
		func() field {
			f := intField("max_connections_per_ip", 0, "max_conn_per_ip", "The most connections one client address may open, 2 to 10; 0 for no limit.", 0, 10)
			f.check = func(v attr.Value) string {
				if n := v.(types.Int64).ValueInt64(); n == 1 || n < 0 || n > 10 {
					return fmt.Sprintf("The limit is 0 (none) or 2 to 10; got %d.", n)
				}

				return ""
			}

			return f
		}(),
		boolField("bandwidth_limit_enabled", 0, "enable_flow_ctrl", "Whether `max_upload_rate` and `max_download_rate` apply."),
		intField("max_upload_rate", 0, "maxuploadrate", "The upload limit per connection, in KB/s; 0 for none.", 0, 1<<31-1),
		intField("max_download_rate", 0, "maxdownloadrate", "The download limit per connection, in KB/s; 0 for none.", 0, 1<<31-1),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		if cfg.set("passive_port_min") != cfg.set("passive_port_max") {
			diags.AddAttributeError(path.Root("passive_port_min"), "Incomplete passive range", "Set passive_port_min and passive_port_max together.")
			return
		}

		lo, okLo := cfg.knownInt("passive_port_min")
		hi, okHi := cfg.knownInt("passive_port_max")

		if !okLo || !okHi {
			return
		}

		if lo > hi {
			diags.AddAttributeError(path.Root("passive_port_max"), "Invalid passive range", "passive_port_max is below passive_port_min.")
		}

		if port, ok := cfg.knownInt("port"); ok && port >= lo && port <= hi {
			diags.AddAttributeError(path.Root("port"), "Invalid FTP port", "The FTP port lies inside the passive range.")
		}
	},
}

// NewFileServiceFTPResource returns the synology_fileservice_ftp resource.
func NewFileServiceFTPResource() resource.Resource { return newSettings(ftpSpec)() }
