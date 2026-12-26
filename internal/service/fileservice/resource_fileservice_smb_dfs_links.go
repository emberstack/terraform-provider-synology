package fileservice

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var dfsLinkTypes = map[string]attr.Type{
	"folder": types.StringType, "name": types.StringType, "server": types.StringType, "share": types.StringType, "enabled": types.BoolType,
}

// badLinkName is what DSM refuses as a link name (2002), and the names no
// folder entry can have.
var badLinkName = regexp.MustCompile(`^\.$|^\.\.$|^\._|[/:]`)

// remoteTarget splits DSM's source_folder, \\server\share.
func remoteTarget(s string) (server, share string, ok bool) {
	rest, found := strings.CutPrefix(s, `\\`)
	if !found {
		return "", "", false
	}

	server, share, ok = strings.Cut(rest, `\`)

	return server, share, ok && server != "" && share != ""
}

func decodeDFSLinks(o dsm.Object) (attr.Value, error) {
	links, err := dsmfileservice.DFSLinks(o)
	if err != nil {
		return nil, err
	}

	if links == nil {
		return types.SetNull(types.ObjectType{AttrTypes: dfsLinkTypes}), nil
	}

	elems := make([]attr.Value, 0, len(links))

	for _, l := range links {
		server, share, ok := remoteTarget(l.Source)
		if !ok {
			// Shown as DSM has it, so a plan can replace it.
			server, share = l.Source, ""
		}

		elems = append(elems, types.ObjectValueMust(dfsLinkTypes, map[string]attr.Value{
			"folder": types.StringValue(l.Folder), "name": types.StringValue(l.Name),
			"server": types.StringValue(server), "share": types.StringValue(share), "enabled": types.BoolValue(l.Enabled),
		}))
	}

	return types.SetValueMust(types.ObjectType{AttrTypes: dfsLinkTypes}, elems), nil
}

func encodeDFSLinks(v attr.Value, _ values) map[string]any {
	rules := []map[string]any{}

	for _, e := range v.(types.Set).Elements() {
		a := e.(types.Object).Attributes()
		rules = append(rules, map[string]any{
			"enabled":       a["enabled"].(types.Bool).ValueBool(),
			"link_name":     a["name"].(types.String).ValueString(),
			"link_to":       a["folder"].(types.String).ValueString(),
			"source_folder": `\\` + a["server"].(types.String).ValueString() + `\` + a["share"].(types.String).ValueString(),
		})
	}

	return map[string]any{"rules": rules}
}

// dfsLinkEntries returns "folder/name" of each link.
func dfsLinkEntries(v attr.Value) []string {
	set, ok := v.(types.Set)
	if !ok || !kit.Known(set) {
		return nil
	}

	var out []string

	for _, e := range set.Elements() {
		a := e.(types.Object).Attributes()
		out = append(out, a["folder"].(types.String).ValueString()+"/"+a["name"].(types.String).ValueString())
	}

	return out
}

func checkDFSLinks(v attr.Value) string {
	seen := map[string]bool{}

	for _, e := range v.(types.Set).Elements() {
		obj, ok := e.(types.Object)
		if !ok || obj.IsUnknown() || obj.IsNull() {
			continue
		}

		a := obj.Attributes()

		folder, okF := a["folder"].(types.String)
		name, okN := a["name"].(types.String)
		server, okS := a["server"].(types.String)
		share, okH := a["share"].(types.String)

		if !okF || !okN || !okS || !okH || folder.IsUnknown() || name.IsUnknown() || server.IsUnknown() || share.IsUnknown() {
			continue
		}

		if why := client.CheckNASPath(folder.ValueString()); why != "" {
			return fmt.Sprintf("The folder %q %s.", folder.ValueString(), why)
		}

		if n := name.ValueString(); n == "" || badLinkName.MatchString(n) {
			return fmt.Sprintf("The link name %q is not valid: not empty, without / or :, and not ., .. or starting with ._.", n)
		}

		for what, s := range map[string]string{"server": server.ValueString(), "share": share.ValueString()} {
			if s == "" || strings.ContainsAny(s, `\/`) {
				return fmt.Sprintf("The %s %q must be a non-empty name without slashes or backslashes.", what, s)
			}
		}

		key := folder.ValueString() + "/" + name.ValueString()
		if seen[key] {
			return fmt.Sprintf("Two links are named %s.", key)
		}

		seen[key] = true
	}

	return ""
}

var dfsLinksSpec = &spec{
	typeName: "fileservice_smb_dfs_links",
	id:       "smb_dfs_links",
	kind:     "SMB DFS links",
	description: "The complete set of SMB DFS links (Control Panel > File Services > SMB > Advanced Settings > Others > DFS): " +
		"each makes a folder of this DSM refer SMB clients to a shared folder on another server. Clients follow them only while " +
		"`synology_fileservice_smb`'s `dfs_enabled` is on. DSM's own page creates links only while DSM is joined to a domain or LDAP " +
		"directory; the API takes them without. The set is authoritative: a link it does not hold is removed, and creating the " +
		"resource refuses while DSM has links it does not list (import instead), and an apply refuses when DSM's links changed " +
		"after the plan. DSM does not check that the remote share exists.",
	lock:   dsmfileservice.APIMSDFS,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.MSDFS},
	fields: []field{{
		name: "links",
		attr: schema.SetNestedAttribute{
			Description:   "The links, at most 1024.",
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.Set{kit.KeepUnset()},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"folder":  schema.StringAttribute{Description: "The folder of this DSM the link lives in, as a NAS path such as `/share/folder`.", Required: true},
				"name":    schema.StringAttribute{Description: "The link's name in that folder: without `/` or `:`, not `.` or `..`, and not starting with `._`.", Required: true},
				"server":  schema.StringAttribute{Description: "The server the link refers to, such as `nas.example.com`.", Required: true},
				"share":   schema.StringAttribute{Description: "The shared folder on that server.", Required: true},
				"enabled": schema.BoolAttribute{Description: "Whether the link is active.", Required: true},
			}},
		},
		decode:  decodeDFSLinks,
		encode:  encodeDFSLinks,
		check:   checkDFSLinks,
		entries: dfsLinkEntries,
	}},
}

// NewFileServiceSMBDFSLinksResource returns the synology_fileservice_smb_dfs_links resource.
func NewFileServiceSMBDFSLinksResource() resource.Resource { return &settingsResource{s: dfsLinksSpec} }
