package container

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*containerRegistryResource)(nil)
	_ resource.ResourceWithImportState    = (*containerRegistryResource)(nil)
	_ resource.ResourceWithIdentity       = (*containerRegistryResource)(nil)
	_ resource.ResourceWithValidateConfig = (*containerRegistryResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*containerRegistryResource)(nil)
)

const registryKind = "container registry"

// NewContainerRegistryResource returns the synology_container_registry
// resource.
func NewContainerRegistryResource() resource.Resource {
	return &containerRegistryResource{}
}

type containerRegistryResource struct {
	data *kit.ProviderData
}

type containerRegistryResourceModel struct {
	Name              types.String `tfsdk:"name"`
	URL               types.String `tfsdk:"url"`
	Username          types.String `tfsdk:"username"`
	PasswordWO        types.String `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64  `tfsdk:"password_wo_version"`
	TrustSelfSigned   types.Bool   `tfsdk:"trust_self_signed"`
}

type containerRegistryIdentityModel struct {
	Name types.String `tfsdk:"name"`
}

func (r *containerRegistryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_registry"
}

func (r *containerRegistryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A registry entry of Container Manager (Container Manager > Registry > Settings): a registry's URL and the " +
			"credentials DSM signs in to it with. The password is write-only: it never enters state or plan, and is sent on create and " +
			"whenever `password_wo_version` changes; DSM never returns it. DSM does not contact the registry when the entry is saved. " +
			"Creating refuses an entry that already exists (import it instead). The built-in Docker Hub entry, its mirrors, and which " +
			"registry is active are not managed, because changing them restarts Docker or affects every pull; deleting the active entry " +
			"is refused.",
		Attributes: map[string]schema.Attribute{
			"name": schema.StringAttribute{
				Description:   "Entry name, unique on DSM; names differing only in case are distinct. Changing it replaces the entry.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"url": schema.StringAttribute{
				Description: "Registry URL, such as `https://registry.example.com`: `https://` or `http://`, a host and an optional port " +
					"and path, without credentials, query, fragment or trailing slash.",
				Required: true,
			},
			"username": schema.StringAttribute{
				Description: "User name DSM signs in to the registry with. Defaults to empty, for a registry that needs no sign-in. DSM " +
					"keeps the stored password when the user name changes, so change `password_wo_version` with it.",
				Optional: true,
				Computed: true,
				Default:  stringdefault.StaticString(""),
			},
			"password_wo": schema.StringAttribute{
				Description: "Password, write-only, sent with `username`. Sent on create and whenever `password_wo_version` changes.",
				Optional:    true,
				WriteOnly:   true,
				Sensitive:   true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Setting it on an imported entry sends the password.",
				Optional:    true,
			},
			"trust_self_signed": schema.BoolAttribute{
				Description: "Whether DSM accepts the registry's self-signed certificate. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
		},
	}
}

func (r *containerRegistryResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"name": identityschema.StringAttribute{Description: "Entry name.", RequiredForImport: true},
		},
	}
}

func (r *containerRegistryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// registryURLProblem returns why u is not a URL DSM keeps as written, or "".
func registryURLProblem(u string) string {
	parsed, err := url.Parse(u)

	switch {
	case err != nil:
		return "is not a URL"
	case parsed.Scheme != "https" && parsed.Scheme != "http":
		return "must start with https:// or http://"
	case parsed.Host == "":
		return "has no host"
	case parsed.User != nil:
		return "must not carry credentials; set username and password_wo instead"
	case parsed.RawQuery != "" || parsed.Fragment != "" || strings.ContainsAny(u, "?#"):
		return "must not have a query or fragment"
	case strings.HasSuffix(u, "/"):
		return "must not end with a slash"
	}

	return ""
}

func (r *containerRegistryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config containerRegistryResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Name; known(v) && (strings.TrimSpace(v.ValueString()) != v.ValueString() || v.ValueString() == "") {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Invalid registry name", "The name must not be empty or start or end with a space.")
	}

	if v := config.URL; known(v) {
		if why := registryURLProblem(v.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(tfpath.Root("url"), "Invalid registry URL", "url "+why+".")
		}
	}

	switch {
	case !config.PasswordWO.IsNull() && config.PasswordWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(tfpath.Root("password_wo_version"), "Missing password_wo_version",
			"Set password_wo_version together with password_wo, and change it whenever the password should be sent again.")
	case config.PasswordWO.IsNull() && !config.PasswordWOVersion.IsNull() && !config.PasswordWOVersion.IsUnknown():
		resp.Diagnostics.AddAttributeError(tfpath.Root("password_wo_version"), "password_wo_version without password_wo",
			"password_wo_version only means something together with password_wo.")
	}
}

// registryRotates reports whether the plan sends the password again: a
// known, non-null version that differs from the one in state.
func registryRotates(plan, state containerRegistryResourceModel) bool {
	v := plan.PasswordWOVersion
	if v.IsNull() || v.IsUnknown() {
		return false
	}

	return state.PasswordWOVersion.IsNull() || state.PasswordWOVersion.ValueInt64() != v.ValueInt64()
}

func (r *containerRegistryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state, config containerRegistryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	rotate := registryRotates(plan, state)

	if rotate && config.PasswordWO.IsNull() {
		resp.Diagnostics.AddAttributeError(tfpath.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
	}

	if known(plan.Username) && plan.Username.ValueString() != state.Username.ValueString() && !rotate && !config.PasswordWO.IsNull() {
		resp.Diagnostics.AddAttributeWarning(tfpath.Root("username"), "The password is not sent with the new user name",
			"DSM keeps the stored password when only the user name changes. Change password_wo_version to send the password with it.")
	}
}

func (r *containerRegistryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config containerRegistryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	// Whether DSM keeps registry writes that overlap is not known, so they
	// run one at a time, with the read before and the read-back.
	defer dsm.Serialize(c, registryLock)()
	spec := registrySpec(plan)

	list, err := dsmcontainer.Registries(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container registries before create", err)
		return
	}

	exists := func(list dsmcontainer.RegistryList) bool {
		_, found := list.Find(spec.Name)
		return found
	}

	if exists(list) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container registry already exists",
			fmt.Sprintf("DSM already has a registry entry named %q. The provider never adopts an existing entry; import it with an import block instead.", spec.Name))
		return
	}

	var password client.Secret
	if known(config.PasswordWO) {
		password = client.NewSecret(config.PasswordWO.ValueString())
	}

	if err := dsmcontainer.CreateRegistry(ctx, c, spec, password); err != nil {
		after, readErr := dsmcontainer.Registries(ctx, c)

		switch {
		case readErr == nil && exists(after) && client.OutcomeUnknown(err):
			r.save(ctx, &resp.State, resp.Identity, plan, after, &resp.Diagnostics)
			kit.LostReply(&resp.Diagnostics, registryKind, spec.Name, false)
		case readErr == nil && exists(after):
			resp.Diagnostics.AddAttributeError(tfpath.Root("name"), "Container registry already exists",
				fmt.Sprintf("A registry entry named %q appeared in DSM while this one was being created. The provider never adopts an existing entry; import it with an import block instead.", spec.Name))
			return
		}

		kit.AddError(&resp.Diagnostics, "Creating DSM container registry", err)

		return
	}

	var stored dsmcontainer.RegistryList

	matched, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		l, err := dsmcontainer.Registries(ctx, c)
		stored = l

		return err == nil && registryMatches(l, spec), err
	})

	switch {
	case err != nil:
		kit.CreatedUnread(&resp.Diagnostics, registryKind, spec.Name, err)
	case !exists(stored):
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it", fmt.Sprintf("Registry entry %q is not listed.", spec.Name))
	case !matched:
		r.save(ctx, &resp.State, resp.Identity, plan, stored, &resp.Diagnostics)
		kit.NotStored(&resp.Diagnostics, registryKind, "URL, user name or certificate trust", false)
	default:
		r.save(ctx, &resp.State, resp.Identity, plan, stored, &resp.Diagnostics)
	}
}

func (r *containerRegistryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state containerRegistryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	name := state.Name.ValueString()

	list, err := dsmcontainer.Registries(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container registry", err)
		return
	}

	reg, found := list.Find(name)
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if reg.Builtin {
		resp.Diagnostics.AddError("Built-in registry entry", builtinDetail(name))
		return
	}

	r.save(ctx, &resp.State, resp.Identity, state, list, &resp.Diagnostics)
}

func (r *containerRegistryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config containerRegistryResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state: a password
	// that was never sent must not reach state as sent.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client

	// Whether DSM keeps registry writes that overlap is not known, so they
	// run one at a time, with the read before and the read-back.
	defer dsm.Serialize(c, registryLock)()
	spec := registrySpec(plan)
	rotate := registryRotates(plan, state)

	if rotate && !known(config.PasswordWO) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("password_wo"), "password_wo_version changed, but password_wo is not set",
			"Set password_wo to the new password, or restore password_wo_version.")
		return
	}

	list, err := dsmcontainer.Registries(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container registry before update", err)
		return
	}

	reg, found := list.Find(spec.Name)

	switch {
	case !found:
		resp.Diagnostics.AddError("Container registry is missing on DSM", fmt.Sprintf("DSM no longer lists registry entry %q. Refresh to see what Terraform plans next.", spec.Name))
		return
	case reg.Builtin:
		resp.Diagnostics.AddError("Built-in registry entry", builtinDetail(spec.Name))
		return
	}

	if !rotate && registryMatches(list, spec) {
		r.save(ctx, &resp.State, resp.Identity, plan, list, &resp.Diagnostics)
		return
	}

	var password client.Secret
	if rotate {
		password = client.NewSecret(config.PasswordWO.ValueString())
	}

	writeErr := dsmcontainer.SetRegistry(ctx, c, spec, password)

	var updated dsmcontainer.RegistryList

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM container registry",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			l, err := dsmcontainer.Registries(ctx, c)
			updated = l

			// A password cannot be read back: a failed write that carried
			// one never counts as done.
			return err == nil && registryMatches(l, spec) && (!rotate || writeErr == nil), err
		},
		NotStored: fmt.Sprintf("Registry entry %q reads back differently from the configuration.", spec.Name),
	})

	if writeErr != nil {
		plan.PasswordWOVersion = state.PasswordWOVersion

		if rotate {
			resp.Diagnostics.AddError("The password may not have changed",
				"DSM did not acknowledge the write that carried the new password. The prior password_wo_version is kept, so the next apply sends it again.")
		}
	}

	if _, found := updated.Find(spec.Name); ok || found {
		r.save(ctx, &resp.State, resp.Identity, plan, updated, &resp.Diagnostics)
	}
}

func (r *containerRegistryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state containerRegistryResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	// Whether DSM keeps registry writes that overlap is not known, so they
	// run one at a time, with the read before and the read-back.
	defer dsm.Serialize(c, registryLock)()
	name := state.Name.ValueString()

	list, err := dsmcontainer.Registries(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM container registry before delete", err)
		return
	}

	reg, found := list.Find(name)

	switch {
	case !found:
		return
	case reg.Builtin:
		resp.Diagnostics.AddError("Built-in registry entry", builtinDetail(name))
		return
	case list.Using == name:
		resp.Diagnostics.AddError("The registry entry is active",
			fmt.Sprintf("Container Manager uses registry entry %q for search and pulls. The provider does not switch the active registry, "+
				"which affects every pull; choose another in Container Manager > Registry > Settings first.", name))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM container registry",
		Err:     dsmcontainer.DeleteRegistry(ctx, c, name),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			l, err := dsmcontainer.Registries(ctx, c)
			_, found := l.Find(name)

			return err == nil && !found, err
		},
		NotStored: fmt.Sprintf("Registry entry %q is still listed.", name),
	})
}

func (r *containerRegistryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, tfpath.Root("name"), tfpath.Root("name"), req, resp)
}

func registrySpec(m containerRegistryResourceModel) dsmcontainer.RegistrySpec {
	return dsmcontainer.RegistrySpec{
		Name: m.Name.ValueString(), URL: m.URL.ValueString(), Username: m.Username.ValueString(), TrustSelfSigned: m.TrustSelfSigned.ValueBool(),
	}
}

// registryMatches reports whether l lists spec's entry as spec has it.
func registryMatches(l dsmcontainer.RegistryList, spec dsmcontainer.RegistrySpec) bool {
	reg, found := l.Find(spec.Name)

	return found && reg.URL == spec.URL && str(reg.Username) == spec.Username && reg.TrustSelfSigned == spec.TrustSelfSigned
}

// registryLock serialises the provider's registry writes.
const registryLock = "SYNO.Docker.Registry"

func builtinDetail(name string) string {
	return fmt.Sprintf("DSM ships registry entry %q; it is changed only in Container Manager, because its mirrors restart Docker. "+
		"Remove it from Terraform with a removed block (lifecycle { destroy = false }).", name)
}

// save writes the entry m names, as l lists it, to state and identity. The
// password version is m's.
func (r *containerRegistryResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerRegistryResourceModel, l dsmcontainer.RegistryList, diags *diag.Diagnostics) {
	reg, found := l.Find(m.Name.ValueString())
	if !found {
		return
	}

	m.URL = types.StringValue(reg.URL)
	m.Username = types.StringValue(str(reg.Username))
	m.TrustSelfSigned = types.BoolValue(reg.TrustSelfSigned)
	m.PasswordWO = types.StringNull()

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, containerRegistryIdentityModel{Name: types.StringValue(reg.Name)})...)
	}
}
