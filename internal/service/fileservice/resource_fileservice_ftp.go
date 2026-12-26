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

// The ends of the passive range, by their place in DSM's "low:high".
const (
	passiveLow = iota
	passiveHigh
)

// passivePort reads one end of DSM's stored passive range.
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
		name: name, attr: int64Attr(desc, true),
		decode: lenient(func(o dsm.Object) attr.Value { return passivePort(o, end) }),
		// Both ends are configured together (validate), so either writes
		// the whole range.
		encode: func(_ attr.Value, want values) map[string]any {
			lo, _ := want["passive_port_min"].(types.Int64)
			hi, _ := want["passive_port_max"].(types.Int64)

			return map[string]any{"custom_port": fmt.Sprintf("%d:%d", lo.ValueInt64(), hi.ValueInt64())}
		},
		check: func(v attr.Value) string { return portCheck(v.(types.Int64).ValueInt64()) },
	}
}

// externalIPCheck admits what DSM's page offers as the external address.
func externalIPCheck(s string) string {
	if s == "" {
		return "DSM refuses an empty external address; set external_ip_enabled = false instead."
	}

	if s == "default" || haInterface.MatchString(s) {
		return ""
	}

	return ipv4Check(s)
}

var ftpSpec = &spec{
	typeName: "fileservice_ftp",
	id:       "ftp",
	kind:     "FTP service",
	description: "The FTP and FTPS service (Control Panel > File Services > FTP), with its connection limits. Who may use FTP " +
		"and where they are confined is `synology_fileservice_ftp_security` and `synology_fileservice_ftp_chroot_rules`; SFTP " +
		"is `synology_fileservice_sftp`. The bandwidth schedule is not managed.",
	lock:   dsmfileservice.APIFTP,
	budget: serviceBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.FTP},
	fields: []field{
		boolField("enabled", "enable_ftp", "Whether plain FTP runs."),
		boolField("ftps_enabled", "enable_ftps", "Whether FTPS (FTP over TLS) runs."),
		intField("port", "portnum", "The FTP control port, 1 to 65535.", portCheck),
		// DSM refuses any other (1902).
		intField("idle_timeout", "timeout", "Seconds an idle connection stays open, 1 to 7200.", rangeCheck(1, 7200)),
		boolField("custom_passive_ports", "custom_port_range", "Whether passive connections use `passive_port_min` to `passive_port_max` instead of DSM's default range."),
		passiveField("passive_port_min", passiveLow, "The first passive port. Set with `passive_port_max`; DSM keeps the range also while `custom_passive_ports` is false."),
		passiveField("passive_port_max", passiveHigh, "The last passive port, not below `passive_port_min`."),
		boolField("external_ip_enabled", "use_ext_ip", "Whether DSM answers PASV with `external_ip` instead of its own address."),
		stringField("external_ip", "ext_ip", "The address DSM reports in passive mode while `external_ip_enabled` is true: an IPv4 address, "+
			"`default` for the WAN address DSM detects, or an HA interface such as `ha0`. Empty while DSM has none; DSM refuses to set it "+
			"empty, so turn `external_ip_enabled` off instead.", externalIPCheck),
		boolField("fxp", "enable_fxp", "Whether FXP (server-to-server transfers) is allowed."),
		boolField("ascii_mode", "enable_ascii", "Whether ASCII transfer mode is supported."),
		enumField("utf8_mode", "utf8_mode", "UTF-8 file names: off, negotiated with the client, or forced.",
			option{"disabled", 0}, option{"auto", 1}, option{"forced", 2}),
		enumField("modify_time_standard", "modify_time_std", "The time zone of file times DSM reports (MDTM).",
			option{"utc", "utc"}, option{"local", "local"}),
		intField("max_connections_per_ip", "max_conn_per_ip", "The most connections one client address may open; 0 for no limit. DSM's UI offers 2 to 10.", rangeCheck(0, 1<<31-1)),
		boolField("bandwidth_limit_enabled", "enable_flow_ctrl", "Whether `max_upload_rate` and `max_download_rate` apply."),
		intField("max_upload_rate", "maxuploadrate", "The upload limit per connection, in KB/s; 0 for none.", rangeCheck(0, 1<<31-1)),
		intField("max_download_rate", "maxdownloadrate", "The download limit per connection, in KB/s; 0 for none.", rangeCheck(0, 1<<31-1)),
	},
	validate: func(cfg values, diags *diag.Diagnostics) {
		if cfg.isConfigured("passive_port_min") != cfg.isConfigured("passive_port_max") {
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
	},
}

// NewFileServiceFTPResource returns the synology_fileservice_ftp resource.
func NewFileServiceFTPResource() resource.Resource { return &settingsResource{s: ftpSpec} }
