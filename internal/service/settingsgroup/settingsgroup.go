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
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show a write,
// when the Def sets no Budget.
const readBackBudget = 30 * time.Second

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
	// Read reads the group from DSM. What a write must send back, or a check
	// must know, besides the settings goes into the snapshot (SetSnapshot).
	Read func(ctx context.Context, c *client.Client) (Values, error)
	// Check and Preflight, when set, refuse an apply before anything is sent:
	// state and the secrets' versions keep what they had, nothing on create.
	//
	// Check runs on every apply, also one with nothing to write, and gets
	// DSM's current settings and every configured one.
	Check func(current, want Values) error
	// Preflight runs only before a write that is due, with what Send gets. It
	// may read more of DSM, such as the names DSM offers, and writes nothing.
	Preflight func(ctx context.Context, c *client.Client, current, changed Values) error
	// Send writes changed, the configured settings that differ from current,
	// and secrets, the secrets to send by name. It is called only when one of
	// them is not empty. An error counts as a write DSM may have acted on, so
	// a refusal belongs in Preflight.
	Send func(ctx context.Context, c *client.Client, current, changed Values, secrets map[string]string) error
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
		attrs[s.Name] = kinds[s.Kind].attribute(s.Description)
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
// plans every setting the configuration leaves unset as unknown: the apply
// reads DSM back, and DSM may show another value then, as when one setting
// changes another, or when DSM changed after the plan. A plan with nothing to
// do stays empty.
func (r *settingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	for _, s := range r.def.Settings {
		configured, d := valueOf(ctx, req.Config.GetAttribute, s)
		resp.Diagnostics.Append(d...)

		if configured.IsNull() {
			resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root(s.Name), kinds[s.Kind].unknown)...)
		}
	}
}

// valueOf reads setting s with get, from a configuration, plan or state.
func valueOf(ctx context.Context, get getter, s Setting) (attr.Value, diag.Diagnostics) {
	return kinds[s.Kind].read(ctx, get, path.Root(s.Name))
}

// configuredSettings reads the settings the configuration sets and knows.
func configuredSettings(ctx context.Context, config tfsdk.Config, settings []Setting) (Values, diag.Diagnostics) {
	var diags diag.Diagnostics

	want := Values{}

	for _, s := range settings {
		v, d := valueOf(ctx, config.GetAttribute, s)
		diags.Append(d...)

		if d.HasError() || !known(v) {
			continue
		}

		value, d := kinds[s.Kind].toGo(ctx, v)
		diags.Append(d...)
		want[s.Name] = value
	}

	return want, diags
}

// setState writes the group's settings, as read, and the secrets' versions to
// state; a setting DSM did not return becomes null.
func (r *settingsResource) setState(ctx context.Context, state *tfsdk.State, v Values, versions map[string]types.Int64) diag.Diagnostics {
	var diags diag.Diagnostics

	diags.Append(state.SetAttribute(ctx, path.Root("id"), types.StringValue(r.def.Group))...)

	for _, s := range r.def.Settings {
		value, d := kinds[s.Kind].toAttr(ctx, v[s.Name])
		diags.Append(d...)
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
func (r *settingsResource) versionsIn(ctx context.Context, get getter) (map[string]types.Int64, diag.Diagnostics) {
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

	versions, d := r.versionsIn(ctx, config.GetAttribute)
	diags.Append(d...)

	var priorVersions map[string]types.Int64
	if prior != nil {
		priorVersions, d = r.versionsIn(ctx, prior.GetAttribute)
		diags.Append(d...)
	}

	secrets, d := r.secretsDue(ctx, config, versions, priorVersions)
	diags.Append(d...)

	if diags.HasError() {
		return
	}

	var acknowledged bool

	last, ok := kit.ApplySettings(ctx, diags, r.settingsWrite(want, secrets, &acknowledged))
	if !ok {
		return
	}

	// A secret DSM did not acknowledge keeps its prior version, so the next
	// apply sends it again.
	if len(secrets) > 0 && !acknowledged {
		versions = priorVersions

		diags.AddError("A write-only setting may not have changed",
			"DSM did not acknowledge the write that carried the write-only settings. Their prior versions are kept, so the next apply sends them again.")
	}

	diags.Append(r.setState(ctx, state, last, versions)...)
	kit.SetSettingsIdentity(ctx, identity, r.def.Group, diags)
}

// secretsDue returns the configured secrets to send, by name: all of them on
// create, when priorVersions is nil, and later those whose version changes.
func (r *settingsResource) secretsDue(ctx context.Context, config tfsdk.Config, versions, priorVersions map[string]types.Int64) (map[string]string, diag.Diagnostics) {
	var diags diag.Diagnostics

	due := map[string]string{}

	for _, s := range r.def.Secrets {
		var value types.String

		diags.Append(config.GetAttribute(ctx, path.Root(s.Name), &value)...)

		if !value.IsNull() && kit.SecretRotates(versions[s.version()], priorVersions[s.version()]) {
			due[s.Name] = value.ValueString()
		}
	}

	return due, diags
}

// settingsWrite is the write that makes DSM show want and carries secrets. It
// sets acknowledged once DSM acknowledged the write.
func (r *settingsResource) settingsWrite(want Values, secrets map[string]string, acknowledged *bool) kit.SettingsWrite[Values] {
	c := r.data.Client

	w := kit.SettingsWrite[Values]{
		Kind:   r.def.Kind,
		Budget: r.budget(),
		Read:   func(ctx context.Context) (Values, error) { return r.def.Read(ctx, c) },
		Write: func(ctx context.Context, current Values) (bool, error) {
			if r.def.Check != nil {
				if err := r.def.Check(current, want); err != nil {
					return false, err
				}
			}

			changed, differs := kit.MergeSettings(current, want)
			if !differs && len(secrets) == 0 {
				return false, nil
			}

			if changed == nil {
				changed = Values{}
			}

			if err := r.preflight(ctx, current, changed); err != nil {
				return false, err
			}

			err := r.def.Send(ctx, c, current, changed, secrets)
			*acknowledged = err == nil

			return true, err
		},
		Shows: func(s Values) bool { return kit.SettingsShow(s, want) },
	}

	if r.def.Lock != "" {
		w.Lock = func() func() { return dsm.Serialize(c, r.def.Lock) }
	}

	return w
}

// preflight is why a write that is due must not be sent, or nil.
func (r *settingsResource) preflight(ctx context.Context, current, changed Values) error {
	if r.def.Preflight != nil {
		return r.def.Preflight(ctx, r.data.Client, current, changed)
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
