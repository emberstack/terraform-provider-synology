// Package acl holds synology_acl, the resource and the data source: the
// Windows ACL of a folder or file inside a shared folder.
package acl

import (
	"context"
	"fmt"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	dsmacl "github.com/emberstack/terraform-provider-synology/internal/dsm/acl"
)

// appliesTo are the places an entry can apply, in the provider's names.
var appliesTo = []string{"this_folder", "child_folders", "child_files"}

// principalTypes are DSM's owner types.
var principalTypes = []string{dsmacl.OwnerUser, dsmacl.OwnerGroup, dsmacl.OwnerOwner, dsmacl.OwnerEveryone}

// entryModel is one access-control entry as the resource holds it.
type entryModel struct {
	PrincipalType types.String `tfsdk:"principal_type"`
	Principal     types.String `tfsdk:"principal"`
	Type          types.String `tfsdk:"type"`
	Permissions   types.Set    `tfsdk:"permissions"`
	AppliesTo     types.Set    `tfsdk:"applies_to"`
	NoPropagate   types.Bool   `tfsdk:"no_propagate"`
}

// toEntry turns a configured entry into DSM's.
func toEntry(ctx context.Context, m entryModel, diags *diag.Diagnostics) dsmacl.Entry {
	var perms, where []string
	diags.Append(m.Permissions.ElementsAs(ctx, &perms, false)...)
	diags.Append(m.AppliesTo.ElementsAs(ctx, &where, false)...)

	e := dsmacl.Entry{
		OwnerType:      m.PrincipalType.ValueString(),
		OwnerName:      m.Principal.ValueString(),
		Deny:           m.Type.ValueString() == "deny",
		Permissions:    map[string]bool{},
		ThisFolder:     slices.Contains(where, "this_folder"),
		ChildFolders:   slices.Contains(where, "child_folders"),
		ChildFiles:     slices.Contains(where, "child_files"),
		AllDescendants: !m.NoPropagate.ValueBool(),
	}

	switch e.OwnerType {
	case dsmacl.OwnerOwner:
		e.OwnerName = dsmacl.OwnerName
	case dsmacl.OwnerEveryone:
		e.OwnerName = dsmacl.EveryoneName
	}

	for _, p := range perms {
		e.Permissions[p] = true
	}

	return e
}

// fromEntry turns DSM's entry into the provider's.
func fromEntry(e dsmacl.Entry) entryModel {
	var perms, where []attr.Value

	for _, p := range dsmacl.Permissions {
		if e.Permissions[p] {
			perms = append(perms, types.StringValue(p))
		}
	}

	for i, on := range []bool{e.ThisFolder, e.ChildFolders, e.ChildFiles} {
		if on {
			where = append(where, types.StringValue(appliesTo[i]))
		}
	}

	principal := types.StringValue(e.OwnerName)
	if e.OwnerType == dsmacl.OwnerOwner || e.OwnerType == dsmacl.OwnerEveryone {
		principal = types.StringNull()
	}

	kind := "allow"
	if e.Deny {
		kind = "deny"
	}

	return entryModel{
		PrincipalType: types.StringValue(e.OwnerType),
		Principal:     principal,
		Type:          types.StringValue(kind),
		Permissions:   types.SetValueMust(types.StringType, perms),
		AppliesTo:     types.SetValueMust(types.StringType, where),
		NoPropagate:   types.BoolValue(!e.AllDescendants),
	}
}

// sameSet reports whether two entry lists hold the same entries, in any
// order: DSM may list explicit entries in another order than they were sent.
func sameSet(a, b []dsmacl.Entry) bool {
	if len(a) != len(b) {
		return false
	}

	used := make([]bool, len(b))

outer:
	for _, x := range a {
		for j, y := range b {
			if !used[j] && dsmacl.Same(x, y) {
				used[j] = true
				continue outer
			}
		}

		return false
	}

	return true
}

// unrecognised returns the first entry naming a principal DSM does not
// recognise, which the provider cannot write back, or nil.
func unrecognised(entries []dsmacl.Entry) *dsmacl.Entry {
	for i, e := range entries {
		if e.OwnerName == "" {
			return &entries[i]
		}
	}

	return nil
}

// describe names an entry in messages.
func describe(e dsmacl.Entry) string {
	if e.OwnerName == "" {
		return fmt.Sprintf("an unrecognised %s", e.OwnerType)
	}

	return fmt.Sprintf("%s %q", e.OwnerType, e.OwnerName)
}
