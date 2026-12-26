// Package kit holds the Terraform machinery resources and data sources share:
// provider data, diagnostics from errors, read-back convergence, private
// state, and the messages every resource words the same way.
package kit

import (
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"

	"github.com/emberstack/terraform-provider-synology/internal/client"
)

// AddError turns err into an error diagnostic. Errors whose message is known
// to be free of secrets (the client's types, Problem, a family's SafeError)
// are shown as they are; anything else is shown by type only, because its text
// may quote a URL or a request.
func AddError(diags *diag.Diagnostics, summary string, err error) {
	diags.AddError(summary, detail(err))
}

// AddWarning is AddError for an error that did not stop the operation.
func AddWarning(diags *diag.Diagnostics, summary string, err error) {
	diags.AddWarning(summary, detail(err))
}

// AddAttributeError is AddError for an error in the attribute at p.
func AddAttributeError(diags *diag.Diagnostics, p path.Path, summary string, err error) {
	diags.AddAttributeError(p, summary, detail(err))
}

func detail(err error) string {
	if client.IsSafe(err) {
		return err.Error()
	}

	return fmt.Sprintf("internal error (%T); this is a provider bug", err)
}

// ReplacedDetail explains an object DSM still lists under the name in state,
// but with a different identifier: someone deleted it and created another.
func ReplacedDetail(kind, name, idName, inDSM, inState string) string {
	return fmt.Sprintf("DSM's %s %q has %s %s, but state has %s, so it is not the %s Terraform manages, and the provider will not change or delete it. "+
		"Delete it in DSM to have Terraform create it again, or forget the old one with a removed block (lifecycle { destroy = false }) "+
		"and import the new one.", kind, name, idName, inDSM, inState, kind)
}

// ProtectionDetail explains a refused destroy of a protected object.
func ProtectionDetail(kind, name string) string {
	return fmt.Sprintf("The %s %q has deletion_protection = true. Set it to false and apply first, or remove the resource from "+
		"Terraform with a removed block (lifecycle { destroy = false }) to stop managing it without deleting it.", kind, name)
}

// LostReply reports a create whose reply never arrived while an object of
// that name exists now. The caller saves it to state with this error, which
// Terraform records as tainted.
func LostReply(diags *diag.Diagnostics, kind, name string, protected bool) {
	diags.AddError("DSM "+kind+" created, but the reply was lost",
		fmt.Sprintf("The %s %q exists now, but DSM's answer to the create did not arrive, so the provider cannot confirm it is the one it created. "+
			"It is saved as tainted. %s Check it in DSM: if it is the one you meant to create, run terraform untaint to keep it; "+
			"if not, delete it in DSM and the next apply creates it.", kind, name, taintedNext(protected)))
}

// CreatedUnread reports a create DSM acknowledged when the object could not
// be read back. Nothing is saved, so the next apply finds the object and
// refuses it; importing it puts it under management.
func CreatedUnread(diags *diag.Diagnostics, kind, name string, err error) {
	AddError(diags, "Reading DSM "+kind+" after create", err)
	diags.AddError("DSM "+kind+" created, but not saved to state",
		fmt.Sprintf("DSM acknowledged creating the %s %q, but it could not be read back, so it is not in state. "+
			"Import it with an import block once DSM answers again.", kind, name))
}

// NotStored reports a create DSM accepted but stored differently from the
// configuration. The caller saves what DSM holds with this error, which
// Terraform records as tainted.
func NotStored(diags *diag.Diagnostics, kind, fields string, protected bool) {
	diags.AddError("DSM did not store the "+kind+" as configured",
		fmt.Sprintf("The %s was created, but its %s reads back differently from the configuration. It is saved as tainted. %s "+
			"Run terraform untaint to correct it in place with the next apply.", kind, fields, taintedNext(protected)))
}

func taintedNext(protected bool) string {
	if protected {
		return "Deletion protection stops Terraform from replacing it."
	}

	return "The next apply replaces it: deletes it and creates it again."
}
