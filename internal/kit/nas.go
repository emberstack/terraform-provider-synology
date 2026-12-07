package kit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Every resource is bound to the NAS it was created on or imported from: its
// private state keeps a digest of DSM's model and serial number, and an
// operation through an endpoint that reaches another NAS is refused before the
// resource reads or writes anything. State without a binding is bound on first
// use. A plan that creates an object (also a tainted object's replacement)
// carries the NAS it was made on, so the replacement of a tainted object in a
// saved plan is refused on another NAS.
// With AllowNASRebind the refusal becomes a warning and the resource is bound
// to the NAS reached now, for a NAS that replaced the old one; the new binding
// is saved by a run that refreshes or changes the resource.
//
// Terraform shows a tainted object's private state to neither the plan nor
// its replacement's Delete, so an apply with -refresh=false that replaces a
// tainted object is bound only by that plan: on another NAS it is not
// refused.

// nasKey is the binding's private-state key; Markers have their own.
const nasKey = "synology_nas"

// NASIdentity reads which NAS the provider reaches: DSM's model and serial
// number.
type NASIdentity func(ctx context.Context) (model, serial string, err error)

// nasCache holds the digest of the NAS the provider reaches once it has been
// read. A failed read is not kept, so the next operation tries again.
type nasCache struct {
	mu     sync.Mutex
	digest string
}

var errNoSerial = &Problem{What: "DSM reports no serial number (Control Panel > Info Center), so the provider cannot tell which NAS it reaches"}

// NASDigest is the binding of a NAS: a hex SHA-256 of its model and serial
// number. It only tells NASes apart: a serial number is printed on the NAS and
// not secret, and its digest is unkeyed, so it can be guessed from the model
// and serial number.
func NASDigest(model, serial string) string {
	sum := sha256.Sum256([]byte("synology-nas\x00" + model + "\x00" + serial))
	return hex.EncodeToString(sum[:])
}

// nas returns the digest of the NAS the provider reaches, or "" when the
// provider has no way to tell (no Identify).
func (p *ProviderData) nas(ctx context.Context) (string, error) {
	if p.Identify == nil {
		return "", nil
	}

	p.nasCache.mu.Lock()
	defer p.nasCache.mu.Unlock()

	if p.nasCache.digest != "" {
		return p.nasCache.digest, nil
	}

	model, serial, err := p.Identify(ctx)
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(serial) == "" {
		return "", errNoSerial
	}

	p.nasCache.digest = NASDigest(model, serial)

	return p.nasCache.digest, nil
}

// nasBinding is the binding as private state keeps it.
type nasBinding struct {
	V   int    `json:"v"`
	NAS string `json:"nas"`
}

// readBinding returns the digest p binds the resource to, or "" for none. An
// unreadable binding counts as none, with a warning.
func readBinding(ctx context.Context, p PrivateReader) (string, diag.Diagnostics) {
	if isNil(p) {
		return "", nil
	}

	raw, diags := p.GetKey(ctx, nasKey)
	if diags.HasError() || len(raw) == 0 {
		return "", diags
	}

	var b nasBinding
	if err := json.Unmarshal(raw, &b); err != nil || b.V != 1 || !isDigest(b.NAS) {
		diags.AddWarning("Unreadable NAS binding",
			"The resource's binding to its NAS in private state is not valid; the resource is bound again to the NAS the provider reaches.")

		return "", diags
	}

	return b.NAS, diags
}

// writeBinding binds the resource in p to the NAS whose digest is digest.
func writeBinding(ctx context.Context, p PrivateWriter, digest string) diag.Diagnostics {
	if isNil(p) {
		return nil
	}

	raw, err := json.Marshal(nasBinding{V: 1, NAS: digest})
	if err != nil {
		var diags diag.Diagnostics
		diags.AddError("Cannot encode private state", "This is a provider bug.")

		return diags
	}

	return p.SetKey(ctx, nasKey, raw)
}

func isDigest(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}

	_, err := hex.DecodeString(s)

	return err == nil
}

// Bindable reports why BindToNAS cannot wrap r, or nil. The wrapper forwards
// Configure, ImportState, IdentitySchema, ModifyPlan and ValidateConfig, so r
// must implement the first three and none of the interfaces it does not
// forward.
func Bindable(r resource.Resource) error {
	var missing, extra []string

	if _, ok := r.(resource.ResourceWithConfigure); !ok {
		missing = append(missing, "Configure")
	}

	if _, ok := r.(resource.ResourceWithImportState); !ok {
		missing = append(missing, "ImportState")
	}

	if _, ok := r.(resource.ResourceWithIdentity); !ok {
		missing = append(missing, "IdentitySchema")
	}

	if _, ok := r.(resource.ResourceWithMoveState); ok {
		extra = append(extra, "MoveState")
	}

	if _, ok := r.(resource.ResourceWithUpgradeState); ok {
		extra = append(extra, "UpgradeState")
	}

	if _, ok := r.(resource.ResourceWithUpgradeIdentity); ok {
		extra = append(extra, "UpgradeIdentity")
	}

	if _, ok := r.(resource.ResourceWithConfigValidators); ok {
		extra = append(extra, "ConfigValidators")
	}

	if len(missing) == 0 && len(extra) == 0 {
		return nil
	}

	return fmt.Errorf("%T: the NAS binding needs %v and does not forward %v", r, missing, extra)
}

// BindToNAS wraps a resource constructor so every resource it makes is bound
// to its NAS. A resource Bindable refuses is a provider bug, and panics.
func BindToNAS(f func() resource.Resource) func() resource.Resource {
	return func() resource.Resource {
		r := f()
		if err := Bindable(r); err != nil {
			panic(err)
		}

		return &nasBound{inner: r}
	}
}

// nasBound is a resource bound to its NAS.
type nasBound struct {
	inner resource.Resource
	data  *ProviderData
}

var (
	_ resource.ResourceWithConfigure      = (*nasBound)(nil)
	_ resource.ResourceWithImportState    = (*nasBound)(nil)
	_ resource.ResourceWithIdentity       = (*nasBound)(nil)
	_ resource.ResourceWithModifyPlan     = (*nasBound)(nil)
	_ resource.ResourceWithValidateConfig = (*nasBound)(nil)
)

// Unwrap returns the wrapped resource.
func (b *nasBound) Unwrap() resource.Resource { return b.inner }

func (b *nasBound) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	b.inner.Metadata(ctx, req, resp)
}

func (b *nasBound) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	b.inner.Schema(ctx, req, resp)
}

func (b *nasBound) IdentitySchema(ctx context.Context, req resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	b.inner.(resource.ResourceWithIdentity).IdentitySchema(ctx, req, resp)
}

// Configure keeps the provider data for the binding; the wrapped resource
// reports any problem with it.
func (b *nasBound) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	b.data, _ = ProviderDataFrom(req.ProviderData)
	b.inner.(resource.ResourceWithConfigure).Configure(ctx, req, resp)
}

func (b *nasBound) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	if r, ok := b.inner.(resource.ResourceWithValidateConfig); ok {
		r.ValidateConfig(ctx, req, resp)
	}
}

// current returns the digest of the NAS the provider reaches, or "" when the
// binding is off (no provider data, or no way to tell). ok is false after an
// error.
func (b *nasBound) current(ctx context.Context, diags *diag.Diagnostics) (digest string, ok bool) {
	if b.data == nil {
		return "", true
	}

	digest, err := b.data.nas(ctx)
	if err != nil {
		AddError(diags, "Cannot tell which NAS the provider reaches", err)
		return "", false
	}

	return digest, true
}

// check refuses a resource bound to another NAS than the one the provider
// reaches, and binds one that has no binding (or is rebound) in to. It
// reports whether the operation may go on.
func (b *nasBound) check(ctx context.Context, from PrivateReader, to PrivateWriter, diags *diag.Diagnostics) bool {
	var local diag.Diagnostics
	defer func() { diags.Append(local...) }()

	digest, ok := b.current(ctx, &local)
	if !ok {
		return false
	}

	if digest == "" {
		return true
	}

	stored, d := readBinding(ctx, from)
	local.Append(d...)

	if stored != "" && stored != digest {
		if !b.data.AllowNASRebind {
			local.AddError("Resource belongs to another NAS",
				"This resource was created on, or imported from, another NAS than the one the provider reaches now: DSM's model and "+
					"serial number differ. Nothing was read or changed. Point the provider's endpoint at the NAS the resource belongs to. "+
					"If this NAS replaced that one, set allow_nas_rebind (or SYNOLOGY_ALLOW_NAS_REBIND) for one run that refreshes (not "+
					"-refresh=false) to bind the resource to this NAS; otherwise remove the resource from state and import it from this NAS.")

			return false
		}

		local.AddWarning("Resource bound to another NAS",
			"This resource was bound to another NAS than the one the provider reaches now: DSM's model and serial number differ. "+
				"allow_nas_rebind is set, so the resource is bound to this NAS by this run if it refreshes: a run with -refresh=false "+
				"saves the new binding only for resources it changes. Turn allow_nas_rebind off once every resource is rebound.")
	}

	if stored != digest {
		local.Append(writeBinding(ctx, to, digest)...)
	}

	return !local.HasError()
}

func (b *nasBound) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	digest, ok := b.current(ctx, &resp.Diagnostics)
	if !ok {
		return
	}

	// Bound before the resource runs: a create that saves state and then
	// fails (tainted) is bound as well.
	if digest != "" {
		if resp.Diagnostics.Append(writeBinding(ctx, resp.Private, digest)...); resp.Diagnostics.HasError() {
			return
		}
	}

	b.inner.Create(ctx, req, resp)
}

func (b *nasBound) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	if !b.check(ctx, req.Private, resp.Private, &resp.Diagnostics) {
		return
	}

	b.inner.Read(ctx, req, resp)
}

// ModifyPlan checks the binding of a resource that exists, so a plan without
// a refresh is refused too. A plan that creates one is bound to the NAS
// reached now: the Delete of the tainted object it replaces reads that
// binding from the plan.
func (b *nasBound) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	switch {
	case !req.State.Raw.IsNull():
		if !b.check(ctx, req.Private, resp.Private, &resp.Diagnostics) {
			return
		}
	case !req.Plan.Raw.IsNull():
		digest, ok := b.current(ctx, &resp.Diagnostics)
		if !ok {
			return
		}

		if digest != "" {
			if resp.Diagnostics.Append(writeBinding(ctx, resp.Private, digest)...); resp.Diagnostics.HasError() {
				return
			}
		}
	}

	if r, ok := b.inner.(resource.ResourceWithModifyPlan); ok {
		r.ModifyPlan(ctx, req, resp)
	}
}

func (b *nasBound) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	if !b.check(ctx, req.Private, resp.Private, &resp.Diagnostics) {
		resp.State.Raw = req.State.Raw.Copy()
		return
	}

	b.inner.Update(ctx, req, resp)
}

func (b *nasBound) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	if !b.check(ctx, req.Private, nil, &resp.Diagnostics) {
		return
	}

	b.inner.Delete(ctx, req, resp)
}

func (b *nasBound) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	digest, ok := b.current(ctx, &resp.Diagnostics)
	if !ok {
		return
	}

	b.inner.(resource.ResourceWithImportState).ImportState(ctx, req, resp)

	if digest != "" && !resp.Diagnostics.HasError() {
		resp.Diagnostics.Append(writeBinding(ctx, resp.Private, digest)...)
	}
}
