package fileservice

import (
	"context"
	"encoding/json"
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

func decodeChrootRules(o dsm.Object) attr.Value {
	listType := types.ObjectType{AttrTypes: chrootRuleTypes}

	raw, ok := o["rules"]
	if !ok {
		return types.ListNull(listType)
	}

	var rules []dsm.Object
	if json.Unmarshal(raw, &rules) != nil {
		return types.ListNull(listType)
	}

	elems := make([]attr.Value, 0, len(rules))

	for _, r := range rules {
		typ, name, p := r.String("type"), r.String("name"), r.String("path")
		if typ == nil || name == nil || p == nil {
			return types.ListNull(listType)
		}

		vals := map[string]attr.Value{"user": types.StringNull(), "group": types.StringNull(), "root": types.StringValue(strings.TrimPrefix(*p, "/"))}

		switch *typ {
		case "user":
			vals["user"] = types.StringValue(*name)
		case "group":
			vals["group"] = types.StringValue(*name)
		default:
			return types.ListNull(listType)
		}

		elems = append(elems, types.ObjectValueMust(chrootRuleTypes, vals))
	}

	return types.ListValueMust(listType, elems)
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
	group:    "ftp_chroot_rules",
	kind:     "FTP chroot rules",
	description: "The complete, ordered list of FTP chroot rules (Control Panel > File Services > FTP > General > Advanced " +
		"Settings > Select users): each confines a user or a group to their home folder or to one shared folder. The rules " +
		"apply while `synology_fileservice_ftp_security`'s `chroot_users` is on. The list is authoritative: a rule it does not " +
		"hold is removed, creating the resource refuses while DSM has a rule for a user or group it does not list (import " +
		"instead), and an apply refuses when DSM's rules changed after the plan.",
	lock:   dsmfileservice.APIFTPChroot,
	budget: readBackBudget,
	parts:  []part{{group: dsmfileservice.FTPChroot}},
	fields: []field{{
		name: "rules", part: 0,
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
					Description: "Where they are confined: `home` for their home folder (needs the user home service), or a shared folder's name.",
					Required:    true,
				},
			}},
		},
		decode:        decodeChrootRules,
		encode:        encodeChrootRules,
		authoritative: true,
		check: func(v attr.Value) string {
			seen := map[string]bool{}

			for i, e := range v.(types.List).Elements() {
				obj, ok := e.(types.Object)
				if !ok || obj.IsNull() || obj.IsUnknown() {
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
					if why := shareNameCheck(r); why != "" {
						return fmt.Sprintf("Rule %d: %s", i+1, why)
					}
				}

				key := "user:" + user.ValueString()
				if !group.IsNull() {
					key = "group:" + group.ValueString()
				}

				if seen[key] {
					return fmt.Sprintf("Rule %d repeats %s; each user and group has one rule.", i+1, strings.Replace(key, ":", " ", 1))
				}

				seen[key] = true
			}

			return ""
		},
	}},
	prepare: func(_ context.Context, _ *client.Client, want values, cur reading, creating bool) error {
		if !creating {
			return nil
		}

		wanted := map[string]bool{}
		for _, k := range chrootKeys(want["rules"]) {
			wanted[k] = true
		}

		var extra []string

		for _, k := range chrootKeys(cur.vals["rules"]) {
			if !wanted[k] {
				extra = append(extra, strings.Replace(k, ":", " ", 1))
			}
		}

		if len(extra) > 0 {
			return problem("DSM already has FTP chroot rules for %s, which the configuration does not list. A new resource cannot "+
				"show their removal in its plan; import the resource with the ID ftp_chroot_rules instead, or add them.", strings.Join(extra, ", "))
		}

		return nil
	},
}

// chrootKeys returns "user:<name>" or "group:<name>" for each rule.
func chrootKeys(v attr.Value) []string {
	l, ok := v.(types.List)
	if !ok || l.IsNull() || l.IsUnknown() {
		return nil
	}

	var out []string

	for _, e := range l.Elements() {
		a := e.(types.Object).Attributes()
		if g, ok := a["group"].(types.String); ok && !g.IsNull() {
			out = append(out, "group:"+g.ValueString())
		} else if u, ok := a["user"].(types.String); ok {
			out = append(out, "user:"+u.ValueString())
		}
	}

	return out
}

// NewFileServiceFTPChrootRulesResource returns the synology_fileservice_ftp_chroot_rules resource.
func NewFileServiceFTPChrootRulesResource() resource.Resource { return newSettings(ftpChrootSpec)() }
