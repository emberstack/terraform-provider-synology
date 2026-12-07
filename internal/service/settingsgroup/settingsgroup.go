// Package settingsgroup is the settings-resource engine several service
// families share for their setting groups. A setting group is described by a
// Def: its settings, its write-only secrets, and how to read and write it. The
// engine builds the schema with the kit's settings helpers and runs
// kit.ApplySettings: a setting left unset is not managed, a write carries only
// what differs, every write is read back, and destroy leaves DSM as it is.
// When an update is due, the settings the configuration leaves unset are
// planned as unknown, because the apply's read-back fills them with whatever
// DSM shows then.
package settingsgroup

import (
	"context"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write,
// when the Def sets no Budget.
const readBackBudget = 30 * time.Second

// Values holds settings by attribute name, as Go values: bool, int64,
// string, or a sorted []string or []int64 for a set. A setting DSM did not
// return is absent.
type Values map[string]any

// Kind is the type of a setting's attribute.
type Kind int

// Bool, Int and String hold one value; StringSet and IntSet hold a set.
const (
	Bool Kind = iota + 1
	Int
	String
	StringSet
	IntSet
)

// Setting is one Optional and Computed attribute of a setting group.
type Setting struct {
	Name        string
	Kind        Kind
	Description string
}

// Secret is a write-only setting, such as a password, with its version
// attribute, named Name + "_version". The secret is sent on create and when
// the version changes; it is never read, stored or compared.
type Secret struct {
	Name        string
	Description string
	// SentWith names settings DSM may store against the secret, such as the
	// account a password belongs to: a change to one of them is refused,
	// at plan time and again before the write, unless the secret is sent in
	// the same apply. What DSM does with such a change alone is not known,
	// and the secret cannot be read back to find out.
	SentWith []string
}

func (s Secret) version() string { return s.Name + "_version" }

// Def describes one setting group.
type Def struct {
	// TypeName is the type without "synology_".
	TypeName string
	// Group is the id, the identity and the only import ID.
	Group string
	// Kind names the group in messages, such as "Resource Monitor settings".
	Kind        string
	Description string
	Settings    []Setting
	Secrets     []Secret
	// Lock, when set, serialises the whole read, write and read-back with
	// other writers of the same key.
	Lock string
	// Budget bounds the read-back; readBackBudget when zero.
	Budget time.Duration
	// Read reads the group from DSM.
	Read func(ctx context.Context, c *client.Client) (Values, error)
	// Send writes changed, the configured settings that differ from current,
	// and secrets, the secrets to send by name. It is called only when one of
	// them is not empty.
	Send func(ctx context.Context, c *client.Client, current, changed Values, secrets map[string]string) error
	// Check, when set, runs before a write with DSM's current settings and the
	// configured ones; an error stops the apply before anything is sent, also
	// when DSM already shows the configured settings.
	Check func(current, want Values) error
	// Validate, when set, checks the configured settings that are known.
	Validate func(want Values, diags *diag.Diagnostics)
}

// New returns the resource that manages the setting group def describes.
func New(def Def) resource.Resource {
	return &settingsResource{def: def}
}

type settingsResource struct {
	data *kit.ProviderData
	def  Def
}

var (
	_ resource.ResourceWithConfigure      = (*settingsResource)(nil)
	_ resource.ResourceWithIdentity       = (*settingsResource)(nil)
	_ resource.ResourceWithImportState    = (*settingsResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*settingsResource)(nil)
	_ resource.ResourceWithValidateConfig = (*settingsResource)(nil)
)

func (r *settingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_" + r.def.TypeName
}

func (r *settingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := map[string]schema.Attribute{"id": kit.SettingsIDAttribute(r.def.Group)}

	for _, s := range r.def.Settings {
		switch s.Kind {
		case Bool:
			attrs[s.Name] = schema.BoolAttribute{Description: s.Description, Optional: true, Computed: true, PlanModifiers: []planmodifier.Bool{kit.KeepUnset()}}
		case Int:
			attrs[s.Name] = schema.Int64Attribute{Description: s.Description, Optional: true, Computed: true, PlanModifiers: []planmodifier.Int64{kit.KeepUnset()}}
		case String:
			attrs[s.Name] = schema.StringAttribute{Description: s.Description, Optional: true, Computed: true, PlanModifiers: []planmodifier.String{kit.KeepUnset()}}
		case StringSet:
			attrs[s.Name] = schema.SetAttribute{Description: s.Description, ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{kit.KeepUnset()}}
		case IntSet:
			attrs[s.Name] = schema.SetAttribute{Description: s.Description, ElementType: types.Int64Type, Optional: true, Computed: true, PlanModifiers: []planmodifier.Set{kit.KeepUnset()}}
		}
	}

	for _, s := range r.def.Secrets {
		attrs[s.Name] = schema.StringAttribute{
			Description: s.Description + " Write-only: never stored in state or plans, and never read from DSM. " +
				"Sent when the resource is created and whenever `" + s.version() + "` changes.",
			Optional: true, WriteOnly: true, Sensitive: true,
		}
		attrs[s.version()] = schema.Int64Attribute{
			Description: "Any number; change it to send `" + s.Name + "` again. Set it together with `" + s.Name + "`.",
			Optional:    true,
		}
	}

	resp.Schema = schema.Schema{
		Description: r.def.Description + " " + kit.SettingsDescription(r.def.Group),
		Attributes:  attrs,
	}
}

func (r *settingsResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(r.def.Group)
}

func (r *settingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *settingsResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	for _, s := range r.def.Secrets {
		var value types.String

		var version types.Int64

		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(s.Name), &value)...)
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(s.version()), &version)...)

		if value.IsUnknown() || version.IsUnknown() {
			continue
		}

		if value.IsNull() != version.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root(s.version()), "Set "+s.Name+" and "+s.version()+" together",
				"`"+s.version()+"` tells the provider when to send `"+s.Name+"` again, so each needs the other.")
		}
	}

	if r.def.Validate == nil || resp.Diagnostics.HasError() {
		return
	}

	want, diags := configuredSettings(ctx, req.Config, r.def.Settings)
	resp.Diagnostics.Append(diags...)

	if !resp.Diagnostics.HasError() {
		r.def.Validate(want, &resp.Diagnostics)
	}
}

// ModifyPlan runs only when an update is due, that is when the plan differs
// from state: a configured setting changes, or a secret's version does. It
// refuses a change to a setting a secret is sent with (SentWith) unless the
// secret's version changes too, and plans every setting the configuration
// leaves unset as unknown: the apply reads DSM back, and DSM may show another
// value then, as when one setting changes another, or when DSM changed after
// the plan. A plan with nothing to do stays empty.
func (r *settingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	for _, sec := range r.def.Secrets {
		var planned, prior types.Int64

		resp.Diagnostics.Append(req.Plan.GetAttribute(ctx, path.Root(sec.version()), &planned)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(sec.version()), &prior)...)

		if planned.IsUnknown() || (!planned.IsNull() && !planned.Equal(prior)) {
			continue
		}

		for _, name := range sec.SentWith {
			s, ok := r.setting(name)
			if !ok {
				continue
			}

			configured, d := valueOf(ctx, req.Config.GetAttribute, s)
			resp.Diagnostics.Append(d...)

			was, d := valueOf(ctx, req.State.GetAttribute, s)
			resp.Diagnostics.Append(d...)

			if !configured.IsNull() && !configured.IsUnknown() && !configured.Equal(was) {
				resp.Diagnostics.AddAttributeError(path.Root(name), "Changing "+name+" needs "+sec.Name,
					sentWithDetail(name, sec))
			}
		}
	}

	for _, s := range r.def.Settings {
		configured, d := valueOf(ctx, req.Config.GetAttribute, s)
		resp.Diagnostics.Append(d...)

		if configured.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(s.Name), unknownOf(s))...)
		}
	}
}

func sentWithDetail(name string, sec Secret) string {
	return "DSM may store " + name + " against " + sec.Name + ", which cannot be read back, so a change to it is sent only " +
		"together with " + sec.Name + ": set " + sec.Name + " and change " + sec.version() + " in the same apply."
}

// setting returns the setting named name.
func (r *settingsResource) setting(name string) (Setting, bool) {
	for _, s := range r.def.Settings {
		if s.Name == name {
			return s, true
		}
	}

	return Setting{}, false
}

// valueOf reads setting s with get, from a configuration, plan or state.
func valueOf(ctx context.Context, get func(context.Context, path.Path, any) diag.Diagnostics, s Setting) (attr.Value, diag.Diagnostics) {
	p := path.Root(s.Name)

	switch s.Kind {
	case Bool:
		var v types.Bool
		d := get(ctx, p, &v)

		return v, d
	case Int:
		var v types.Int64
		d := get(ctx, p, &v)

		return v, d
	case String:
		var v types.String
		d := get(ctx, p, &v)

		return v, d
	default:
		var v types.Set
		d := get(ctx, p, &v)

		return v, d
	}
}

// unknownOf is an unknown value of setting s's type.
func unknownOf(s Setting) attr.Value {
	switch s.Kind {
	case Bool:
		return types.BoolUnknown()
	case Int:
		return types.Int64Unknown()
	case String:
		return types.StringUnknown()
	case StringSet:
		return types.SetUnknown(types.StringType)
	default:
		return types.SetUnknown(types.Int64Type)
	}
}

// configuredSettings reads the settings the configuration sets and knows.
func configuredSettings(ctx context.Context, config tfsdk.Config, settings []Setting) (Values, diag.Diagnostics) {
	var diags diag.Diagnostics

	want := Values{}

	for _, s := range settings {
		p := path.Root(s.Name)

		switch s.Kind {
		case Bool:
			var v types.Bool

			diags.Append(config.GetAttribute(ctx, p, &v)...)

			if !v.IsNull() && !v.IsUnknown() {
				want[s.Name] = v.ValueBool()
			}
		case Int:
			var v types.Int64

			diags.Append(config.GetAttribute(ctx, p, &v)...)

			if !v.IsNull() && !v.IsUnknown() {
				want[s.Name] = v.ValueInt64()
			}
		case String:
			var v types.String

			diags.Append(config.GetAttribute(ctx, p, &v)...)

			if !v.IsNull() && !v.IsUnknown() {
				want[s.Name] = v.ValueString()
			}
		case StringSet, IntSet:
			var v types.Set

			diags.Append(config.GetAttribute(ctx, p, &v)...)

			if v.IsNull() || v.IsUnknown() || !setKnown(v) {
				continue
			}

			if s.Kind == StringSet {
				items := []string{}
				diags.Append(v.ElementsAs(ctx, &items, false)...)
				slices.Sort(items)
				want[s.Name] = items
			} else {
				items := []int64{}
				diags.Append(v.ElementsAs(ctx, &items, false)...)
				slices.Sort(items)
				want[s.Name] = items
			}
		}
	}

	return want, diags
}

func setKnown(v types.Set) bool {
	for _, e := range v.Elements() {
		if e.IsUnknown() {
			return false
		}
	}

	return true
}

// setState writes the group's settings, as read, and the secrets' versions to
// state; a setting DSM did not return becomes null.
func (r *settingsResource) setState(ctx context.Context, state *tfsdk.State, v Values, versions map[string]types.Int64) diag.Diagnostics {
	var diags diag.Diagnostics

	diags.Append(state.SetAttribute(ctx, path.Root("id"), types.StringValue(r.def.Group))...)

	for _, s := range r.def.Settings {
		var value attr.Value

		switch s.Kind {
		case Bool:
			value = types.BoolNull()
			if b, ok := v[s.Name].(bool); ok {
				value = types.BoolValue(b)
			}
		case Int:
			value = types.Int64Null()
			if n, ok := v[s.Name].(int64); ok {
				value = types.Int64Value(n)
			}
		case String:
			value = types.StringNull()
			if str, ok := v[s.Name].(string); ok {
				value = types.StringValue(str)
			}
		case StringSet:
			value = types.SetNull(types.StringType)

			if items, ok := v[s.Name].([]string); ok {
				set, d := types.SetValueFrom(ctx, types.StringType, items)
				diags.Append(d...)
				value = set
			}
		case IntSet:
			value = types.SetNull(types.Int64Type)

			if items, ok := v[s.Name].([]int64); ok {
				set, d := types.SetValueFrom(ctx, types.Int64Type, items)
				diags.Append(d...)
				value = set
			}
		}

		diags.Append(state.SetAttribute(ctx, path.Root(s.Name), value)...)
	}

	for _, s := range r.def.Secrets {
		version, ok := versions[s.version()]
		if !ok {
			version = types.Int64Null()
		}

		diags.Append(state.SetAttribute(ctx, path.Root(s.version()), version)...)
	}

	return diags
}

// versionsIn reads the secrets' versions with get: from state, plan or
// configuration.
func (r *settingsResource) versionsIn(ctx context.Context, get func(context.Context, path.Path, any) diag.Diagnostics) (map[string]types.Int64, diag.Diagnostics) {
	var diags diag.Diagnostics

	out := map[string]types.Int64{}

	for _, s := range r.def.Secrets {
		var v types.Int64

		diags.Append(get(ctx, path.Root(s.version()), &v)...)
		out[s.version()] = v
	}

	return out, diags
}

func (r *settingsResource) budget() time.Duration {
	if r.def.Budget > 0 {
		return r.data.Budget(r.def.Budget)
	}

	return r.data.Budget(readBackBudget)
}

// apply makes DSM show the configuration. prior is the state before an
// update, or nil on create.
func (r *settingsResource) apply(ctx context.Context, config tfsdk.Config, prior *tfsdk.State, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	want, d := configuredSettings(ctx, config, r.def.Settings)
	diags.Append(d...)

	newVersions, d := r.versionsIn(ctx, config.GetAttribute)
	diags.Append(d...)

	var priorVersions map[string]types.Int64
	if prior != nil {
		priorVersions, d = r.versionsIn(ctx, prior.GetAttribute)
		diags.Append(d...)
	}

	secrets := map[string]string{}

	for _, s := range r.def.Secrets {
		var value types.String

		diags.Append(config.GetAttribute(ctx, path.Root(s.Name), &value)...)

		priorVersion, had := priorVersions[s.version()]
		if !value.IsNull() && (!had || !priorVersion.Equal(newVersions[s.version()])) {
			secrets[s.Name] = value.ValueString()
		}
	}

	if diags.HasError() {
		return
	}

	c := r.data.Client
	secretsDue, secretsAcknowledged := len(secrets) > 0, false

	// refused is why the write was refused before anything was sent. It is
	// an error even when DSM already shows the configured settings: a secret
	// due was not sent, or DSM is not in a state the resource manages.
	var refused error

	w := kit.SettingsWrite[Values]{
		Kind:   r.def.Kind,
		Budget: r.budget(),
		Read:   func(ctx context.Context) (Values, error) { return r.def.Read(ctx, c) },
		Write: func(ctx context.Context, current Values) (bool, error) {
			if r.def.Check != nil {
				if err := r.def.Check(current, want); err != nil {
					refused = err
					return false, nil
				}
			}

			if err := r.checkSentWith(current, want, secrets); err != nil {
				refused = err
				return false, nil
			}

			changed, differs := kit.MergeSettings(current, want, false)
			if !differs && !secretsDue {
				return false, nil
			}

			if changed == nil {
				changed = map[string]any{}
			}

			err := r.def.Send(ctx, c, current, changed, secrets)
			secretsAcknowledged = secretsDue && err == nil

			return true, err
		},
		Shows: func(s Values) bool { return kit.SettingsShow(s, want) },
	}

	if r.def.Lock != "" {
		w.Lock = func() func() { return dsm.Serialize(c, r.def.Lock) }
	}

	last, ok := kit.ApplySettings(ctx, diags, w)
	if !ok {
		return
	}

	// Nothing was sent: state keeps what it had (nothing, on create), the
	// secrets' prior versions included, so the next apply tries again.
	if refused != nil {
		kit.AddError(diags, "Writing DSM "+r.def.Kind, refused)
		return
	}

	// A secret DSM did not acknowledge keeps its prior version, so the next
	// apply sends it again.
	versions := newVersions
	if secretsDue && !secretsAcknowledged {
		versions = priorVersions

		diags.AddError("A write-only setting may not have changed",
			"DSM did not acknowledge the write that carried the write-only settings. Their prior versions are kept, so the next apply sends them again.")
	}

	diags.Append(r.setState(ctx, state, last, versions)...)
	kit.SetSettingsIdentity(ctx, identity, r.def.Group, diags)
}

// checkSentWith refuses a configured setting that differs from DSM's current
// one while a secret it is sent with (SentWith) is not sent: the plan-time
// check cannot see DSM on create, nor a change DSM saw after the plan.
func (r *settingsResource) checkSentWith(current, want Values, secrets map[string]string) error {
	for _, sec := range r.def.Secrets {
		if _, sent := secrets[sec.Name]; sent {
			continue
		}

		for _, name := range sec.SentWith {
			v, configured := want[name]
			if !configured {
				continue
			}

			if _, differs := kit.MergeSettings(current, Values{name: v}, false); differs {
				return kit.Problemf("%s", sentWithDetail(name, sec))
			}
		}
	}

	return nil
}

func (r *settingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.apply(ctx, req.Config, nil, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *settingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	v, err := r.def.Read(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+r.def.Kind, err)
		return
	}

	versions, diags := r.versionsIn(ctx, req.State.GetAttribute)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(r.setState(ctx, &resp.State, v, versions)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, r.def.Group, &resp.Diagnostics)
}

func (r *settingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, req.Config, &req.State, &resp.State, resp.Identity, &resp.Diagnostics)
}

// Delete forgets the group; DSM keeps its settings.
func (r *settingsResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *settingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, r.def.Group, req, resp)
}

// BoolValue, IntValue and StringValue copy a field DSM returned into v.
func BoolValue(v Values, name string, p *bool) {
	if p != nil {
		v[name] = *p
	}
}

func IntValue(v Values, name string, p *int64) {
	if p != nil {
		v[name] = *p
	}
}

func StringValue(v Values, name string, p *string) {
	if p != nil {
		v[name] = *p
	}
}

// BoolOf, IntOf and StringOf return a pointer to the setting in v, or nil.
func BoolOf(v Values, name string) *bool {
	if b, ok := v[name].(bool); ok {
		return &b
	}

	return nil
}

func IntOf(v Values, name string) *int64 {
	if n, ok := v[name].(int64); ok {
		return &n
	}

	return nil
}

func StringOf(v Values, name string) *string {
	if s, ok := v[name].(string); ok {
		return &s
	}

	return nil
}
