package fileservice

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfileservice "github.com/emberstack/terraform-provider-synology/internal/dsm/fileservice"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// Every file-service setting group is a settings resource (kit's settings
// pattern) described by a spec: its parts (one get/set API each) and its
// fields (one attribute each, with how it reads from and writes to DSM). One
// implementation serves them all.

// serviceBudget bounds the read-back of a service whose write restarts it.
const serviceBudget = 90 * time.Second

// readBackBudget bounds the read-back of the other setting groups and of
// rsync accounts.
const readBackBudget = 60 * time.Second

// values maps attribute names to values.
type values map[string]attr.Value

// field is one attribute of a settings resource.
type field struct {
	name string
	// partIndex is the index in spec.parts of the setting group the attribute
	// lives in: 0, the first one, unless the field says otherwise.
	partIndex int
	attr      schema.Attribute
	// decode reads the attribute from the part's get reply. A key DSM does
	// not return reads as null. Only a list in the configuration's hands
	// (entries) can fail, on an entry that cannot be read.
	decode func(o dsm.Object) (attr.Value, error)
	// encode returns the DSM keys that make DSM show v; nil for a
	// read-only attribute. want holds every configured attribute.
	encode func(v attr.Value, want values) map[string]any
	// check returns why a configured, known value is invalid, or "".
	check func(v attr.Value) string
	// entries is set for a list the configuration holds whole, and names each
	// entry of one, such as "user anna". Such a list is written whole, which
	// removes the entries the configuration does not hold, so a write the
	// plan did not show is refused (unplannedRemoval).
	entries func(v attr.Value) []string
}

func (f field) managed() bool { return f.encode != nil }

// spec describes one settings resource.
type spec struct {
	// typeName follows the provider's name, such as "fileservice_smb".
	typeName string
	// id is the resource's id and its only import ID, such as "smb".
	id string
	// kind names the group in messages, such as "SMB service".
	kind        string
	description string
	// lock is the in-process lock key held from the first read to the last.
	lock   string
	budget time.Duration
	// parts are the setting groups the resource reads and writes.
	parts  []dsmfileservice.Group
	fields []field
	// validate checks rules between configured values: every attribute the
	// configuration sets, known or not. A rule with an unknown value waits
	// for the apply, where every value is known.
	validate func(cfg values, diags *diag.Diagnostics)
	// prepare runs inside the lock when a write is due, before it is sent,
	// with DSM's current values; an error stops the write.
	prepare func(ctx context.Context, c *client.Client, want values, cur reading) error
	// companion adds keys to a write of part i, such as a value DSM resets
	// when another key changes, with DSM's current reading.
	companion func(i int, write map[string]any, want values, cur reading)
}

// reading is one read of every part of a resource.
type reading struct {
	raw  []dsm.Object
	vals values
}

func (s *spec) read(ctx context.Context, c *client.Client) (reading, error) {
	r := reading{vals: values{}}

	for _, p := range s.parts {
		o, err := dsmfileservice.Get(ctx, c, p)
		if err != nil {
			return reading{}, err
		}

		r.raw = append(r.raw, o)
	}

	for _, f := range s.fields {
		v, err := f.decode(r.raw[f.partIndex])
		if err != nil {
			return reading{}, err
		}

		r.vals[f.name] = v
	}

	return r, nil
}

// isConfigured reports whether the configuration sets name, known or not.
func (v values) isConfigured(name string) bool {
	x, ok := v[name]
	return ok && x != nil && !x.IsNull()
}

// known returns name's value when the configuration sets it to a known
// value.
func (v values) known(name string) (attr.Value, bool) {
	x, ok := v[name]
	if !ok || x == nil || !kit.Known(x) {
		return nil, false
	}

	return x, true
}

func (v values) knownBool(name string) (bool, bool) {
	x, ok := v.known(name)
	b, isBool := x.(types.Bool)

	return b.ValueBool(), ok && isBool
}

func (v values) knownInt(name string) (int64, bool) {
	x, ok := v.known(name)
	n, isInt := x.(types.Int64)

	return n.ValueInt64(), ok && isInt
}

func (v values) knownString(name string) (string, bool) {
	x, ok := v.known(name)
	s, isString := x.(types.String)

	return s.ValueString(), ok && isString
}

// shows reports whether r shows every wanted value.
func shows(r reading, want values) bool {
	for name, v := range want {
		if have, ok := r.vals[name]; !ok || !have.Equal(v) {
			return false
		}
	}

	return true
}

// unplannedRemoval refuses to write a list the configuration holds whole when
// that would remove entries the plan did not show. prior is the state the plan
// was made against, nil on create: a list DSM changed since is refused, and so
// is one the state does not hold while DSM has entries the configuration does
// not. A list DSM's reply lacks is never written: what the write would remove is
// not known. A list the write does not change is not checked.
func (s *spec) unplannedRemoval(cur reading, want, prior values) error {
	for _, f := range s.fields {
		if f.entries == nil {
			continue
		}

		have := cur.vals[f.name]

		v, ok := want[f.name]
		if !ok || have.Equal(v) {
			continue
		}

		if have.IsNull() {
			return kit.Problemf("DSM's reply does not hold its %s (%s), so writing the configured list whole could remove entries "+
				"nobody has seen. Nothing was written.", s.kind, f.name)
		}

		if p, ok := prior.known(f.name); ok {
			if !have.Equal(p) {
				return kit.Problemf("DSM's %s (%s) changed after the plan was made, so writing the configured list whole would drop a change "+
					"nobody reviewed. Run terraform plan again.", s.kind, f.name)
			}

			continue
		}

		listed := f.entries(v)
		extra := slices.DeleteFunc(f.entries(have), func(e string) bool { return slices.Contains(listed, e) })

		if len(extra) == 0 {
			continue
		}

		if prior != nil {
			return kit.Problemf("DSM's %s (%s) already hold %s, which the configuration does not list and the plan did not show. "+
				"Run terraform plan again.", s.kind, f.name, strings.Join(extra, ", "))
		}

		return kit.Problemf("DSM's %s (%s) already hold %s, which the configuration does not list. A new resource cannot show their "+
			"removal in its plan; import the resource with the ID %s instead, or add them.", s.kind, f.name, strings.Join(extra, ", "), s.id)
	}

	return nil
}

// writes builds the changes, per part, that make DSM show want.
func (s *spec) writes(cur reading, want values) map[int]map[string]any {
	out := map[int]map[string]any{}

	for _, f := range s.fields {
		v, ok := want[f.name]
		if !ok || cur.vals[f.name].Equal(v) {
			continue
		}

		if out[f.partIndex] == nil {
			out[f.partIndex] = map[string]any{}
		}

		maps.Copy(out[f.partIndex], f.encode(v, want))
	}

	for i, w := range out {
		if s.companion != nil {
			s.companion(i, w, want, cur)
		}
	}

	return out
}

// settingsResource is a settings resource built from a spec.
type settingsResource struct {
	s    *spec
	data *kit.ProviderData
}

var (
	_ resource.ResourceWithConfigure      = (*settingsResource)(nil)
	_ resource.ResourceWithIdentity       = (*settingsResource)(nil)
	_ resource.ResourceWithImportState    = (*settingsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*settingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*settingsResource)(nil)
)

func (r *settingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.s.typeName
}

func (r *settingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{"id": kit.SettingsIDAttribute(r.s.id)}
	for _, f := range r.s.fields {
		attrs[f.name] = f.attr
	}

	resp.Schema = schema.Schema{
		Description: r.s.description + " " + kit.SettingsDescription(r.s.id),
		Attributes:  attrs,
	}
}

func (r *settingsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(r.s.id)
}

func (r *settingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// attributes reads every attribute of a configuration, plan or state.
func attributes(ctx context.Context, get func(context.Context, any) diag.Diagnostics, diags *diag.Diagnostics) values {
	var obj types.Object

	diags.Append(get(ctx, &obj)...)
	if diags.HasError() || !kit.Known(obj) {
		return nil
	}

	return obj.Attributes()
}

// configured returns the managed attributes the configuration sets, known
// or not.
func (s *spec) configured(cfg values) values {
	out := values{}

	for _, f := range s.fields {
		if v, ok := cfg[f.name]; ok && f.managed() && !v.IsNull() {
			out[f.name] = v
		}
	}

	return out
}

func (r *settingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	cfg := attributes(ctx, req.Config.Get, &resp.Diagnostics)
	if cfg == nil {
		return
	}

	r.s.check(cfg, &resp.Diagnostics)
}

// check reports what is wrong with a configuration's values: each known one on
// its own, then the rules between them.
func (s *spec) check(cfg values, diags *diag.Diagnostics) {
	for _, f := range s.fields {
		v, ok := cfg.known(f.name)
		if !ok || f.check == nil {
			continue
		}

		if why := f.check(v); why != "" {
			diags.AddAttributeError(path.Root(f.name), "Invalid "+f.name, why)
		}
	}

	if s.validate != nil {
		s.validate(cfg, diags)
	}
}

// ModifyPlan marks the settings the configuration leaves unset as unknown in
// every part whose configured settings change: DSM changes some settings
// itself when others change (turning SMB op locks off turns the leases off),
// so their next value is only known after the apply.
func (r *settingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	cfg := attributes(ctx, req.Config.Get, &resp.Diagnostics)
	plan := attributes(ctx, req.Plan.Get, &resp.Diagnostics)
	state := attributes(ctx, req.State.Get, &resp.Diagnostics)

	if resp.Diagnostics.HasError() || cfg == nil || plan == nil || state == nil {
		return
	}

	want := r.s.configured(cfg)
	changed := map[int]bool{}

	for _, f := range r.s.fields {
		if _, ok := want[f.name]; ok && !plan[f.name].Equal(state[f.name]) {
			changed[f.partIndex] = true
		}
	}

	for _, f := range r.s.fields {
		if _, ok := want[f.name]; ok || !changed[f.partIndex] {
			continue
		}

		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(f.name), unknown(ctx, f.attr.GetType()))...)
	}
}

func unknown(ctx context.Context, t attr.Type) attr.Value {
	v, _ := t.ValueFromTerraform(ctx, tftypes.NewValue(t.TerraformType(ctx), tftypes.UnknownValue))
	return v
}

func null(ctx context.Context, t attr.Type) attr.Value {
	v, _ := t.ValueFromTerraform(ctx, tftypes.NewValue(t.TerraformType(ctx), nil))
	return v
}

func (r *settingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	cfg := attributes(ctx, req.Config.Get, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, r.s.configured(cfg), nil, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *settingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	cfg := attributes(ctx, req.Config.Get, &resp.Diagnostics)
	prior := attributes(ctx, req.State.Get, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, r.s.configured(cfg), prior, &resp.State, resp.Identity, &resp.Diagnostics)
}

// apply makes DSM show want. prior is the state an update's plan was made
// against; nil on create.
func (r *settingsResource) apply(ctx context.Context, want, prior values, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	c := r.data.Client
	s := r.s

	got, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[reading]{
		Kind:   s.kind,
		Budget: r.data.Budget(s.budget),
		Lock:   func() func() { return dsm.Serialize(c, s.lock) },
		Read:   func(ctx context.Context) (reading, error) { return s.read(ctx, c) },
		Write: func(ctx context.Context, cur reading) (bool, error) {
			writes := s.writes(cur, want)
			if len(writes) == 0 {
				return false, nil
			}

			if err := s.unplannedRemoval(cur, want, prior); err != nil {
				return false, err
			}

			if s.prepare != nil {
				if err := s.prepare(ctx, c, want, cur); err != nil {
					return false, err
				}
			}

			for i, p := range s.parts {
				if w, ok := writes[i]; ok {
					if err := dsmfileservice.Write(ctx, c, p, cur.raw[i], w); err != nil {
						return true, err
					}
				}
			}

			return true, nil
		},
		Shows: func(got reading) bool { return shows(got, want) },
	})
	if !ok {
		return
	}

	r.setState(ctx, got.vals, state, identity, diags)
}

func (r *settingsResource) setState(ctx context.Context, vals values, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	for _, f := range r.s.fields {
		v := vals[f.name]
		if v == nil {
			v = null(ctx, f.attr.GetType())
		}

		diags.Append(state.SetAttribute(ctx, path.Root(f.name), v)...)
	}

	diags.Append(state.SetAttribute(ctx, path.Root("id"), types.StringValue(r.s.id))...)
	kit.SetSettingsIdentity(ctx, identity, r.s.id, diags)
}

func (r *settingsResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	got, err := r.s.read(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+r.s.kind, err)
		return
	}

	r.setState(ctx, got.vals, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete leaves DSM's settings as they are.
func (r *settingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *settingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, r.s.id, req, resp)
}
