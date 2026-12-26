// Package principal holds what the resources that belong to a local user or
// group share: finding its ID, the principal_id attribute that binds state to
// it, and the diagnostics for one that was replaced outside Terraform. It is
// no family.
package principal

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmgroup "github.com/emberstack/terraform-provider-synology/internal/dsm/group"
	dsmuser "github.com/emberstack/terraform-provider-synology/internal/dsm/user"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// The values of a principal_type attribute.
const (
	TypeUser  = "user"
	TypeGroup = "group"
)

// ValidType reports whether typ is a principal type.
func ValidType(typ string) bool {
	return typ == TypeUser || typ == TypeGroup
}

// IDName is what DSM calls the ID of a principal of this type.
func IDName(typ string) string {
	if typ == TypeGroup {
		return "gid"
	}

	return "uid"
}

// FindID returns the uid or gid of the local user or group named exactly name.
// It decides absence from the complete user or group list: what DSM's other
// APIs answer for a principal they do not have is ambiguous.
func FindID(ctx context.Context, c *client.Client, typ, name string) (id int64, found bool, err error) {
	if typ == TypeGroup {
		g, found, err := dsmgroup.Find(ctx, c, name)
		if err != nil || !found {
			return 0, false, err
		}

		return *g.GID, true, nil
	}

	u, found, err := dsmuser.Find(ctx, c, name)
	if err != nil || !found {
		return 0, false, err
	}

	return *u.UID, true, nil
}

// IDAttribute is the computed principal_id. held names what the resource gives
// the principal, as in "the old one's <held>".
func IDAttribute(held string) schema.Int64Attribute {
	return schema.Int64Attribute{
		Description: "The user's uid or the group's gid. When DSM lists the principal with another ID, it was deleted and " +
			"created again outside Terraform, and DSM dropped the old one's " + held + ": the resource leaves state with a " +
			"warning, and the next plan shows creating the " + held + " for the new principal. An apply whose plan was made " +
			"before the change is refused.",
		Computed:      true,
		PlanModifiers: []planmodifier.Int64{int64planmodifier.UseNonNullStateForUnknown()},
	}
}

// Principal is a local user or group as DSM lists it.
type Principal struct {
	Type, Name string
	ID         int64
}

// Replaced reports whether DSM's principal has another ID than state: the same
// name, another account. State without an ID (an import, or written before the
// attribute existed) is bound by the next read.
func (p Principal) Replaced(state types.Int64) bool {
	return kit.Known(state) && state.ValueInt64() != p.ID
}

func (p Principal) replacedSummary() string {
	if p.Type == TypeGroup {
		return "Group was replaced outside Terraform"
	}

	return "User was replaced outside Terraform"
}

func (p Principal) replacedDetail(state types.Int64) string {
	return fmt.Sprintf("DSM's %s %q has %s %d, but state has %d: it was deleted and created again outside Terraform",
		p.Type, p.Name, IDName(p.Type), p.ID, state.ValueInt64())
}

// ForgottenWarning is a refresh's report that a resource leaves state because
// its principal was replaced. held is as for IDAttribute.
func (p Principal) ForgottenWarning(state types.Int64, held string) diag.Diagnostic {
	return diag.NewWarningDiagnostic(p.replacedSummary(), fmt.Sprintf("%s, and DSM dropped the old one's %s. Terraform forgets "+
		"the old %[2]s, and the next plan shows creating the configured %[2]s for the new %[3]s.", p.replacedDetail(state), held, p.Type))
}

// ChangedAfterPlanError refuses an apply because the principal was replaced
// after the plan was made.
func (p Principal) ChangedAfterPlanError(state types.Int64, held string) diag.Diagnostic {
	return diag.NewErrorDiagnostic(p.replacedSummary(), fmt.Sprintf("%s after the plan was made, and DSM dropped the old one's "+
		"%s. The provider will not give the new %[3]s the %[2]s planned for the old one. Run terraform plan again: the refresh "+
		"forgets the old %[2]s, and the plan shows creating the configured %[2]s for the new %[3]s.", p.replacedDetail(state), held, p.Type))
}

// LeftAloneWarning is a destroy's report that it changed nothing because the
// principal was replaced.
func (p Principal) LeftAloneWarning(state types.Int64, held string) diag.Diagnostic {
	return diag.NewWarningDiagnostic(p.replacedSummary(), fmt.Sprintf("%s, and DSM dropped the %s Terraform managed. What the new "+
		"%s holds is left as it is.", p.replacedDetail(state), held, p.Type))
}
