package fileservice

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

func text(s string) attr.Value     { return types.StringValue(s) }
func number(n int64) attr.Value    { return types.Int64Value(n) }
func boolean(b bool) attr.Value    { return types.BoolValue(b) }
func names(s ...string) attr.Value { return setOfStrings(s) }

// chrootRule is one element of the rules attribute; an empty user or group is
// not set.
func chrootRule(user, group, root string) attr.Value {
	optional := func(s string) attr.Value {
		if s == "" {
			return types.StringNull()
		}

		return types.StringValue(s)
	}

	return types.ObjectValueMust(chrootRuleTypes, map[string]attr.Value{"user": optional(user), "group": optional(group), "root": text(root)})
}

func chrootRules(rules ...attr.Value) attr.Value {
	return types.ListValueMust(types.ObjectType{AttrTypes: chrootRuleTypes}, rules)
}

func dfsLink(folder, name, server, share string) attr.Value {
	return types.ObjectValueMust(dfsLinkTypes, map[string]attr.Value{
		"folder": text(folder), "name": text(name), "server": text(server), "share": text(share), "enabled": boolean(true),
	})
}

func dfsLinks(links ...attr.Value) attr.Value {
	return types.SetValueMust(types.ObjectType{AttrTypes: dfsLinkTypes}, links)
}

// TestSpecCheck checks what each resource refuses in a configuration. want is
// part of the only expected error, or empty when the configuration is valid.
func TestSpecCheck(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		spec *spec
		cfg  values
		want string
	}{
		"smb valid": {smbSpec, values{"workgroup": text("WORKGROUP"), "wins_server": text(""), "min_protocol": text("smb2"), "max_protocol": text("smb3"),
			"transport_encryption": text("required"), "opportunistic_locking": boolean(false), "veto_files": text("/*.tmp/Thumbs.db/")}, ""},
		"smb workgroup":           {smbSpec, values{"workgroup": text("a workgroup that is long")}, "1 to 15"},
		"smb workgroup star":      {smbSpec, values{"workgroup": text("TFACC*X")}, "without * or"},
		"smb workgroup quote":     {smbSpec, values{"workgroup": text(`TFACC"X`)}, "without * or"},
		"smb workgroup space":     {smbSpec, values{"workgroup": text("TFACC GROUP")}, ""},
		"smb wins":                {smbSpec, values{"wins_server": text("nas.example.com")}, "not an IPv4"},
		"smb min smb3":            {smbSpec, values{"min_protocol": text("smb3")}, ""},
		"smb protocols":           {smbSpec, values{"min_protocol": text("smb2_large_mtu"), "max_protocol": text("smb2")}, "is below min_protocol"},
		"smb encryption":          {smbSpec, values{"max_protocol": text("smb2"), "transport_encryption": text("required")}, "needs max_protocol"},
		"smb encryption op locks": {smbSpec, values{"transport_encryption": text("required"), "opportunistic_locking": boolean(true)}, ""},
		"smb veto pattern":        {smbSpec, values{"veto_files": text("*.tmp")}, "patterns between slashes"},
		"smb veto empty":          {smbSpec, values{"veto_files_enabled": boolean(true), "veto_files": text("")}, "ignores an empty veto file list"},
		"smb leases":              {smbSpec, values{"smb2_leases": boolean(true), "opportunistic_locking": boolean(false)}, "smb2_leases = true needs opportunistic_locking = true"},
		"smb directory leasing":   {smbSpec, values{"smb3_directory_leasing": boolean(true), "opportunistic_locking": boolean(false)}, "smb3_directory_leasing = true needs opportunistic_locking = true"},
		"smb delete veto files":   {smbSpec, values{"delete_veto_files": boolean(true), "veto_files_enabled": boolean(false)}, "delete_veto_files = true needs veto_files_enabled = true"},
		"smb wide links":          {smbSpec, values{"wide_links": boolean(true), "symlinks": boolean(false)}, "wide_links = true needs symlinks = true"},
		"smb multichannel":        {smbSpec, values{"multichannel": boolean(true), "async_read": boolean(false)}, ""},
		"smb dfs":                 {smbSpec, values{"dfs_enabled": boolean(true), "enabled": boolean(false)}, ""},
		"smb pair unset":          {smbSpec, values{"wide_links": boolean(true), "symlinks": types.BoolNull()}, ""},
		"smb pair unknown":        {smbSpec, values{"wide_links": boolean(true), "symlinks": types.BoolUnknown()}, ""},

		"nfs protocol": {nfsSpec, values{"max_protocol": text("nfs5")}, "is not one of"},

		"nfs advanced custom ports":  {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(1), "nlm_port": number(65535)}, ""},
		"nfs advanced no ports":      {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(false), "statd_port": number(0), "nlm_port": number(0)}, ""},
		"nfs advanced port unknown":  {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(40001), "nlm_port": types.Int64Unknown()}, ""},
		"nfs advanced same ports":    {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(40001), "nlm_port": number(40001)}, "must differ"},
		"nfs advanced zero port":     {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(0), "nlm_port": number(40002)}, ""},
		"nfs advanced one port":      {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(40001)}, ""},
		"nfs advanced custom unset":  {nfsAdvancedSpec, values{"statd_port": number(40001), "nlm_port": number(40002)}, ""},
		"nfs advanced custom off":    {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(false), "statd_port": number(40001), "nlm_port": number(40002)}, ""},
		"nfs advanced high port":     {nfsAdvancedSpec, values{"custom_ports_enabled": boolean(true), "statd_port": number(65536), "nlm_port": number(40002)}, "between 1 and 65535; got 65536"},
		"nfs advanced size":          {nfsAdvancedSpec, values{"read_size": number(1000)}, ""},
		"nfs advanced large size":    {nfsAdvancedSpec, values{"write_size": number(100000)}, "between 0 and 99999"},
		"nfs advanced domain":        {nfsAdvancedSpec, values{"nfs4_domain": text(strings.Repeat("x", 511))}, ""},
		"nfs advanced domain length": {nfsAdvancedSpec, values{"nfs4_domain": text(strings.Repeat("x", 512))}, "at most 511 bytes"},

		"ftp valid": {ftpSpec, values{"port": number(65535), "passive_port_min": number(56000), "passive_port_max": number(56010),
			"external_ip": text("default"), "max_connections_per_ip": number(0), "idle_timeout": number(7200)}, ""},
		"ftp port zero":         {ftpSpec, values{"port": number(0)}, "between 1 and 65535; got 0"},
		"ftp port high":         {ftpSpec, values{"port": number(65536)}, "between 1 and 65535; got 65536"},
		"ftp half range":        {ftpSpec, values{"passive_port_min": number(56000)}, "together"},
		"ftp reversed range":    {ftpSpec, values{"passive_port_min": number(56010), "passive_port_max": number(56000)}, "below passive_port_min"},
		"ftp port in range":     {ftpSpec, values{"port": number(56005), "passive_port_min": number(56000), "passive_port_max": number(56010)}, ""},
		"ftp many connections":  {ftpSpec, values{"max_connections_per_ip": number(11)}, ""},
		"ftp fewer than none":   {ftpSpec, values{"max_connections_per_ip": number(-1)}, "between 0 and"},
		"ftp timeout":           {ftpSpec, values{"idle_timeout": number(0)}, "between 1 and 7200"},
		"ftp external ip":       {ftpSpec, values{"external_ip": text("wan")}, "not an IPv4"},
		"ftp external ip empty": {ftpSpec, values{"external_ip": text("")}, "refuses an empty external address"},

		"ftp security no share": {ftpSecuritySpec, values{"anonymous_root_share": text("")}, ""},
		"ftp security share":    {ftpSecuritySpec, values{"anonymous_root_share": text("a/b")}, "not a shared folder's name"},

		"tftp relative root": {tftpSpec, values{"root_folder": text("tfacc-x/boot")}, "absolute, clean path"},
		"tftp client":        {tftpSpec, values{"allowed_clients_start": text("any")}, "not an IPv4"},
		"tftp permission":    {tftpSpec, values{"permission": text("r")}, "is not one of"},
		"tftp timeout":       {tftpSpec, values{"timeout": number(256)}, ""},

		"time machine share": {timeMachineSpec, values{"shares": names("a/b")}, "not a shared folder's name"},

		"chroot valid":          {ftpChrootSpec, values{"rules": chrootRules(chrootRule("u", "", "home"), chrootRule("", "u", "tfacc-s"))}, ""},
		"chroot user and group": {ftpChrootSpec, values{"rules": chrootRules(chrootRule("u", "g", "home"))}, "exactly one of user and group"},
		"chroot neither":        {ftpChrootSpec, values{"rules": chrootRules(chrootRule("", "", "home"))}, "exactly one of user and group"},
		"chroot repeated":       {ftpChrootSpec, values{"rules": chrootRules(chrootRule("", "g", "home"), chrootRule("", "g", "s/folder"))}, ""},
		"chroot root":           {ftpChrootSpec, values{"rules": chrootRules(chrootRule("u", "", "/s"))}, "is not home, a shared folder's name"},

		"dfs valid":     {dfsLinksSpec, values{"links": dfsLinks(dfsLink("/s", "l", "nas.example.com", "x"), dfsLink("/t", "l", "nas.example.com", "x"))}, ""},
		"dfs folder":    {dfsLinksSpec, values{"links": dfsLinks(dfsLink("s", "l", "h", "x"))}, "absolute, clean path"},
		"dfs name":      {dfsLinksSpec, values{"links": dfsLinks(dfsLink("/s", "._l", "h", "x"))}, `link name "._l" is not valid`},
		"dfs long name": {dfsLinksSpec, values{"links": dfsLinks(dfsLink("/s", strings.Repeat("x", 256), "h", "x"))}, ""},
		"dfs share":     {dfsLinksSpec, values{"links": dfsLinks(dfsLink("/s", "l", "h", "a/b"))}, "without slashes"},
		"dfs repeated":  {dfsLinksSpec, values{"links": dfsLinks(dfsLink("/s", "l", "h", "x"), dfsLink("/s", "l", "h", "y"))}, "Two links are named /s/l"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var diags diag.Diagnostics
			tc.spec.check(tc.cfg, &diags)

			if tc.want == "" {
				if diags.HasError() {
					t.Fatalf("refused a valid configuration: %v", diags)
				}

				return
			}

			if len(diags) != 1 || !strings.Contains(diags[0].Detail(), tc.want) {
				t.Fatalf("got %v, want one error with %q", diags, tc.want)
			}
		})
	}
}

// TestSpecs checks that every spec's table holds together: a field of a part
// that does not exist would panic on the first read, and one that encodes
// another type than its attribute's on the first write.
func TestSpecs(t *testing.T) {
	t.Parallel()

	for _, newResource := range Family.Resources {
		r, ok := newResource().(*settingsResource)
		if !ok {
			continue
		}

		seen := map[string]bool{"id": true}

		for _, f := range r.s.fields {
			if seen[f.name] {
				t.Errorf("%s: two attributes are named %s", r.s.typeName, f.name)
			}

			seen[f.name] = true

			if f.partIndex < 0 || f.partIndex >= len(r.s.parts) {
				t.Errorf("%s.%s is in part %d of %d", r.s.typeName, f.name, f.partIndex, len(r.s.parts))
			}

			if f.attr.IsOptional() != f.managed() {
				t.Errorf("%s.%s: optional %v, but written %v", r.s.typeName, f.name, f.attr.IsOptional(), f.managed())
			}

			if f.entries != nil && !f.managed() {
				t.Errorf("%s.%s is an authoritative list no configuration can set", r.s.typeName, f.name)
			}

			// encode and check assert the attribute's type unchecked: one
			// written for another type panics here.
			var v attr.Value

			switch f.attr.GetType() {
			case types.BoolType:
				v = types.BoolValue(true)
			case types.Int64Type:
				v = types.Int64Value(1)
			case types.StringType:
				v = types.StringValue("x")
			default:
				continue
			}

			if f.encode != nil {
				f.encode(v, values{f.name: v})
			}

			if f.check != nil {
				f.check(v)
			}
		}
	}
}

// TestDecodeLists checks that a list the configuration holds whole is an
// error when an entry cannot be read, never an empty or shorter one, and that
// a reply without the chroot rules or DFS links reads as null.
func TestDecodeLists(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		spec  *spec
		field string
		reply string
		// entries are the list's, or nil when it cannot be read.
		entries []string
		// null is set when the reply reads as null.
		null bool
	}{
		"chroot": {spec: ftpChrootSpec, field: "rules", reply: `{"rules":[{"type":"user","name":"u","path":"/home","path_exist":true},{"type":"group","name":"g","path":"/s"}],"total":2}`,
			entries: []string{"user u", "group g"}},
		"chroot none":         {spec: ftpChrootSpec, field: "rules", reply: `{"rules":[],"total":0}`, entries: []string{}},
		"chroot incomplete":   {spec: ftpChrootSpec, field: "rules", reply: `{"rules":[{"type":"user","name":"u","path":"/home"}],"total":2}`},
		"chroot without list": {spec: ftpChrootSpec, field: "rules", reply: `{"total":0}`, null: true},
		"chroot null":         {spec: ftpChrootSpec, field: "rules", reply: `{"rules":null,"total":0}`, null: true},
		"chroot no array":     {spec: ftpChrootSpec, field: "rules", reply: `{"rules":{},"total":0}`},
		"chroot other type":   {spec: ftpChrootSpec, field: "rules", reply: `{"rules":[{"type":"other","name":"u","path":"/home"}],"total":1}`},
		"chroot without path": {spec: ftpChrootSpec, field: "rules", reply: `{"rules":[{"type":"user","name":"u"}],"total":1}`},
		"dfs": {spec: dfsLinksSpec, field: "links", reply: `{"rules":[{"enabled":true,"link_name":"l","link_to":"/s","source_folder":"\\\\nas.example.com\\x"}]}`,
			entries: []string{"/s/l"}},
		"dfs none":           {spec: dfsLinksSpec, field: "links", reply: `{"rules":[]}`, entries: []string{}},
		"dfs without list":   {spec: dfsLinksSpec, field: "links", reply: `{"max_rules":1024}`, null: true},
		"dfs null":           {spec: dfsLinksSpec, field: "links", reply: `{"rules":null}`, null: true},
		"dfs no array":       {spec: dfsLinksSpec, field: "links", reply: `{"rules":{}}`},
		"dfs without source": {spec: dfsLinksSpec, field: "links", reply: `{"rules":[{"enabled":true,"link_name":"l","link_to":"/s"}]}`},
		"time machine":       {spec: timeMachineSpec, field: "shares", reply: `{"time_machine_shares":["b","a"]}`, entries: []string{"a", "b"}},
		"time machine none":  {spec: timeMachineSpec, field: "shares", reply: `{"time_machine_shares":[]}`, entries: []string{}},
		"time machine null":  {spec: timeMachineSpec, field: "shares", reply: `{"time_machine_shares":["a",null]}`},
		"time machine gone":  {spec: timeMachineSpec, field: "shares", reply: `{}`},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			var o dsm.Object
			if err := json.Unmarshal([]byte(tc.reply), &o); err != nil {
				t.Fatal(err)
			}

			for _, f := range tc.spec.fields {
				if f.name != tc.field {
					continue
				}

				v, err := f.decode(o)
				if tc.null {
					if err != nil || !v.IsNull() || !v.Type(t.Context()).Equal(f.attr.GetType()) {
						t.Fatalf("read as %v, %v; want a null %s", v, err, f.attr.GetType())
					}

					return
				}

				if tc.entries == nil {
					if err == nil {
						t.Fatalf("read as %v, want an error", v)
					}

					return
				}

				if err != nil {
					t.Fatal(err)
				}

				if got := strings.Join(f.entries(v), ","); got != strings.Join(tc.entries, ",") {
					t.Fatalf("entries %q, want %q", got, tc.entries)
				}

				return
			}

			t.Fatalf("no attribute %s", tc.field)
		})
	}
}

// TestUnplannedRemoval checks when a list the configuration holds whole may
// be written: DSM has a rule for group g, or answers without the list, and the
// configuration has a rule for user u, with or without the group's.
func TestUnplannedRemoval(t *testing.T) {
	t.Parallel()

	group, user := chrootRule("", "g", "home"), chrootRule("u", "", "home")
	noList := types.ListNull(types.ObjectType{AttrTypes: chrootRuleTypes})
	listed, unlisted := values{"rules": chrootRules(group)}, values{"rules": noList}

	const notSeen = "DSM's reply does not hold its FTP chroot rules (rules)"

	cases := map[string]struct {
		cur, want, prior values
		refusal          string
	}{
		"create would remove":       {listed, values{"rules": chrootRules(user)}, nil, "import the resource with the ID ftp_chroot_rules"},
		"create adds":               {listed, values{"rules": chrootRules(user, group)}, nil, ""},
		"list not configured":       {listed, values{}, nil, ""},
		"planned":                   {listed, values{"rules": chrootRules(user)}, values{"rules": chrootRules(group)}, ""},
		"changed after the plan":    {listed, values{"rules": chrootRules(user)}, values{"rules": chrootRules()}, "changed after the plan was made"},
		"DSM already shows it":      {listed, values{"rules": chrootRules(group)}, values{"rules": chrootRules()}, ""},
		"state without the list":    {listed, values{"rules": chrootRules(user)}, unlisted, "already hold group g, which the configuration does not list and the plan did not show"},
		"state without it, nothing": {listed, values{"rules": chrootRules(user, group)}, unlisted, ""},

		"no list, create":           {unlisted, values{"rules": chrootRules(user)}, nil, notSeen},
		"no list, update":           {unlisted, values{"rules": chrootRules(user)}, listed, notSeen},
		"no list, state without it": {unlisted, values{"rules": chrootRules(user)}, unlisted, notSeen},
		"no list, emptied":          {unlisted, values{"rules": chrootRules()}, unlisted, notSeen},
		"no list, not configured":   {unlisted, values{}, unlisted, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := ftpChrootSpec.unplannedRemoval(reading{vals: tc.cur}, tc.want, tc.prior)

			switch {
			case tc.refusal == "" && err != nil:
				t.Fatalf("refused: %v", err)
			case tc.refusal != "" && (err == nil || !strings.Contains(err.Error(), tc.refusal)):
				t.Fatalf("got %v, want a refusal with %q", err, tc.refusal)
			}
		})
	}
}
