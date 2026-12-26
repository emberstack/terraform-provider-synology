package fileservice

import (
	"fmt"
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

var chrootRuleTypes = map[string]attr.Type{"user": types.StringType, "group": types.StringType, "root": types.StringType}

// homeRoot is the root that confines a user to their home folder.
const homeRoot = "home"

func decodeChrootRules(o dsm.Object) (attr.Value, error) {
	rules, err := dsmfileservice.ChrootRules(o)
	if err != nil {
		return nil, err
	}

	if rules == nil {
		return types.ListNull(types.ObjectType{AttrTypes: chrootRuleTypes}), nil
	}

	elems := make([]attr.Value, 0, len(rules))

	for _, r := range rules {
		vals := map[string]attr.Value{"user": types.StringNull(), "group": types.StringNull(), "root": types.StringValue(strings.TrimPrefix(r.Path, "/"))}
		// The type, "user" or "group", is the attribute that names the rule.
		vals[r.Type] = types.StringValue(r.Name)

		elems = append(elems, types.ObjectValueMust(chrootRuleTypes, vals))
	}

	return types.ListValueMust(types.ObjectType{AttrTypes: chrootRuleTypes}, elems), nil
}

func encodeChrootRules(v attr.Value, _ values) map[string]any {
	rules := []map[string]any{}

	for _, e := range v.(types.List).Elements() {
		a := e.(types.Object).Attributes()
		user, group, root := a["user"].(types.String), a["group"].(types.String), a["root"].(types.String)

		rule := map[string]any{"type": "user", "name": user.ValueString(), "path": "/" + root.ValueString()}
		if !group.IsNull() {
			rule["type"], rule["name"] = "group", group.ValueString()
		}

		rules = append(rules, rule)
	}

	return map[string]any{"rules": rules}
}

var ftpChrootSpec = &spec{
	typeName: "fileservice_ftp_chroot_rules",
	id:       "ftp_chroot_rules",
	kind:     "FTP chroot rules",
	description: "The complete, ordered list of FTP chroot rules (Control Panel > File Services > FTP > General > Advanced " +
		"Settings > Select users): each confines a user or a group to their home folder or to a shared folder or a folder in one. The rules " +
		"apply while `synology_fileservice_ftp_security`'s `chroot_users` is on. The list is authoritative: a rule it does not " +
		"hold is removed, creating the resource refuses while DSM has a rule for a user or group it does not list (import " +
		"instead), and an apply refuses when DSM's rules changed after the plan.",
	lock:   dsmfileservice.APIFTPChroot,
	budget: readBackBudget,
	parts:  []dsmfileservice.Group{dsmfileservice.FTPChroot},
	fields: []field{{
		name: "rules",
		attr: schema.ListNestedAttribute{
			Description: "The rules, in order.",
			Optional:    true,
			Computed:    true,
			PlanModifiers: []planmodifier.List{
				kit.KeepUnset(),
			},
			NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
				"user":  schema.StringAttribute{Description: "The local user the rule confines; set this or `group`.", Optional: true},
				"group": schema.StringAttribute{Description: "The local group the rule confines; set this or `user`.", Optional: true},
				"root": schema.StringAttribute{
					Description: "Where they are confined: `home` for their home folder (needs the user home service), or a shared folder's name, alone or followed by a folder in it, such as `share/folder`.",
					Required:    true,
				},
			}},
		},
		decode:  decodeChrootRules,
		encode:  encodeChrootRules,
		entries: chrootRuleEntries,
		check: func(v attr.Value) string {
			for i, e := range v.(types.List).Elements() {
				obj, ok := e.(types.Object)
				if !ok || !kit.Known(obj) {
					continue
				}

				a := obj.Attributes()
				user, okU := a["user"].(types.String)
				group, okG := a["group"].(types.String)
				root, okR := a["root"].(types.String)

				if !okU || !okG || !okR || user.IsUnknown() || group.IsUnknown() || root.IsUnknown() {
					continue
				}

				if user.IsNull() == group.IsNull() {
					return fmt.Sprintf("Rule %d must set exactly one of user and group.", i+1)
				}

				if r := root.ValueString(); r != homeRoot {
					if client.CheckNASPath("/"+r) != "" {
						return fmt.Sprintf("Rule %d: the root %q is not home, a shared folder's name or share/folder.", i+1, r)
					}
				}
			}

			return ""
		},
	}},
}

// chrootRuleEntry names a rule by whom it confines: a user, or a group when
// one is set.
func chrootRuleEntry(user, group types.String) string {
	if !group.IsNull() {
		return "group " + group.ValueString()
	}

	return "user " + user.ValueString()
}

// chrootRuleEntries names each rule.
func chrootRuleEntries(v attr.Value) []string {
	l, ok := v.(types.List)
	if !ok {
		return nil
	}

	var out []string

	for _, e := range l.Elements() {
		a := e.(types.Object).Attributes()
		out = append(out, chrootRuleEntry(a["user"].(types.String), a["group"].(types.String)))
	}

	return out
}

// NewFileServiceFTPChrootRulesResource returns the synology_fileservice_ftp_chroot_rules resource.
func NewFileServiceFTPChrootRulesResource() resource.Resource {
	return &settingsResource{s: ftpChrootSpec}
}
