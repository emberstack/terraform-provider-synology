package nfsprivilege

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnfs "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show NFS rules.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*nfsPrivilegesResource)(nil)
	_ resource.ResourceWithImportState    = (*nfsPrivilegesResource)(nil)
	_ resource.ResourceWithIdentity       = (*nfsPrivilegesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*nfsPrivilegesResource)(nil)
)

// NewShareNFSPrivilegesResource returns the synology_share_nfs_privileges
// resource.
func NewShareNFSPrivilegesResource() resource.Resource {
	return &nfsPrivilegesResource{}
}

type nfsPrivilegesResource struct {
	data *kit.ProviderData
}

type nfsPrivilegesModel struct {
	ID        types.String `tfsdk:"id"`
	Share     types.String `tfsdk:"share"`
	ShareUUID types.String `tfsdk:"share_uuid"`
	Rules     []ruleModel  `tfsdk:"rules"`
}

type nfsPrivilegesIdentityModel struct {
	Share types.String `tfsdk:"share"`
}

func (r *nfsPrivilegesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_nfs_privileges"
}

func (r *nfsPrivilegesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "The complete, ordered list of NFS rules of one shared folder (Control Panel > Shared Folder > Edit > NFS " +
			"Permissions): which clients may mount it, and how. It is authoritative: DSM's rules become exactly these, in this order. " +
			"Creating refuses a shared folder that already has rules, even the same ones (import them instead). DSM keeps the rules whether the NFS " +
			"service is on or off (Control Panel > File Services > NFS). While the shared folder is unavailable, the rules stay in state " +
			"unchanged; when it is recreated, they leave state with a warning and the next apply writes them to the new folder. " +
			"Destroying removes every rule, which ends NFS access to the shared folder.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The shared folder name.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"share": schema.StringAttribute{
				Description:   "Shared folder name. Changing it removes the rules from the old folder and writes them to the new one.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"share_uuid": schema.StringAttribute{
				Description:   "UUID of the shared folder. The provider refuses to change rules on a folder whose UUID differs from the one in state.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"rules": schema.ListNestedAttribute{
				Description: "NFS rules, in the order DSM applies them. An empty list removes every rule.",
				Required:    true,
				NestedObject: schema.NestedAttributeObject{Attributes: map[string]schema.Attribute{
					"client": schema.StringAttribute{
						Description: "Clients the rule admits: `*`, an IP address, a network such as `192.0.2.0/24` or " +
							"`192.0.2.0/255.255.255.0`, a host name, or a wildcard host name such as `*.example.com`. Each client " +
							"may appear once.",
						Required: true,
					},
					"access": schema.StringAttribute{
						Description: "`read_only` or `read_write`.",
						Required:    true,
					},
					"squash": schema.StringAttribute{
						Description: "User mapping: `none` (no mapping), `root_to_admin`, `root_to_guest`, `all_to_admin` or `all_to_guest`. " +
							"Defaults to `none`.",
						Optional: true,
						Computed: true,
						Default:  stringdefault.StaticString("none"),
					},
					"async": schema.BoolAttribute{
						Description: "Reply to writes before they reach the disk. Defaults to true, as DSM's dialog does.",
						Optional:    true,
						Computed:    true,
						Default:     booldefault.StaticBool(true),
					},
					"allow_nonprivileged_ports": schema.BoolAttribute{
						Description: "Accept requests from ports above 1023. Defaults to false.",
						Optional:    true,
						Computed:    true,
						Default:     booldefault.StaticBool(false),
					},
					"cross_mount": schema.BoolAttribute{
						Description: "Let clients reach mounts below the shared folder, such as its snapshots in `#snapshot`. Defaults to false.",
						Optional:    true,
						Computed:    true,
						Default:     booldefault.StaticBool(false),
					},
					"security": schema.SetAttribute{
						Description: "Security flavours: `sys` (AUTH_SYS), `krb5`, `krb5i` and `krb5p` (Kerberos; they need NFS Kerberos " +
							"settings). At least one. Defaults to `[\"sys\"]`.",
						ElementType: types.StringType,
						Optional:    true,
						Computed:    true,
						Default:     setdefault.StaticValue(types.SetValueMust(types.StringType, []attr.Value{types.StringValue("sys")})),
					},
				}},
			},
		},
	}
}

func (r *nfsPrivilegesResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"share": identityschema.StringAttribute{Description: "Shared folder name.", RequiredForImport: true},
		},
	}
}

func (r *nfsPrivilegesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *nfsPrivilegesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// The rules are read as a list value: the list, a rule or a value in it
	// may be unknown until apply, and each check is skipped while its input
	// is.
	var list types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("rules"), &list)...)

	if resp.Diagnostics.HasError() || list.IsNull() || list.IsUnknown() {
		return
	}

	rules := make([]ruleModel, len(list.Elements()))

	for i, element := range list.Elements() {
		object, ok := element.(types.Object)
		if !ok || object.IsNull() || object.IsUnknown() {
			rules[i] = ruleModel{Client: types.StringUnknown()}
			continue
		}

		if d := object.As(ctx, &rules[i], basetypes.ObjectAsOptions{}); d.HasError() {
			resp.Diagnostics.Append(d...)
			return
		}
	}

	for i, rule := range rules {
		at := path.Root("rules").AtListIndex(i)

		if v := rule.Access; !v.IsNull() && !v.IsUnknown() && accessNames[v.ValueString()] == "" {
			resp.Diagnostics.AddAttributeError(at.AtName("access"), "Invalid access", "Set access to read_only or read_write.")
		}

		if v := rule.Squash; !v.IsNull() && !v.IsUnknown() && squashNames[v.ValueString()] == "" {
			resp.Diagnostics.AddAttributeError(at.AtName("squash"), "Invalid squash",
				"Set squash to none, root_to_admin, root_to_guest, all_to_admin or all_to_guest.")
		}

		if v := rule.Security; !v.IsNull() && !v.IsUnknown() {
			if len(v.Elements()) == 0 {
				resp.Diagnostics.AddAttributeError(at.AtName("security"), "No security flavour", "Name at least one security flavour.")
			}

			for _, element := range v.Elements() {
				s, ok := element.(types.String)
				if !ok || s.IsNull() || s.IsUnknown() {
					continue
				}

				if !slices.Contains(securityNames, s.ValueString()) {
					resp.Diagnostics.AddAttributeError(at.AtName("security"), "Invalid security flavour",
						fmt.Sprintf("%q is not one of sys, krb5, krb5i, krb5p.", s.ValueString()))
				}
			}
		}
	}

	if problems := validateRules(rules); len(problems) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("rules"), "Invalid NFS rules", strings.Join(problems, "; ")+".")
	}
}

func (r *nfsPrivilegesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan nfsPrivilegesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	desired, diags := toRules(ctx, plan.Rules)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, share := r.data.Client, plan.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found {
		resp.Diagnostics.AddAttributeError(path.Root("share"), "No such shared folder", fmt.Sprintf("DSM lists no shared folder named %q.", share))
		return
	}

	current, err := dsmnfs.Load(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
		return
	}

	// Never adopt: rules a new resource would replace cannot show in its
	// plan, and rules it adopted unchanged would be removed by its destroy.
	if len(current) > 0 {
		resp.Diagnostics.AddError("Shared folder already has NFS rules",
			fmt.Sprintf("Shared folder %q already has %d NFS rules, set outside this resource, which it would replace without the plan "+
				"showing them, or remove when destroyed. Import them with an import block to review them as a diff.", share, len(current)))

		return
	}

	r.write(ctx, share, *sh.UUID, current, desired, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *nfsPrivilegesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state nfsPrivilegesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, share := r.data.Client, state.Share.ValueString()
	seen := !state.ShareUUID.IsNull() && !state.ShareUUID.IsUnknown()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	var rules []dsmnfs.Rule
	if found {
		rules, err = dsmnfs.Load(ctx, c, share)

		switch {
		case client.ErrorCode(err) == dsmnfs.CodeNoShare:
			found = false
		case err != nil:
			kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
			return
		}
	}

	if !found || (seen && *sh.UUID != state.ShareUUID.ValueString()) {
		if found {
			resp.Diagnostics.AddWarning("Shared folder was recreated",
				fmt.Sprintf("Shared folder %q has a new UUID, so the NFS rules in state belonged to the folder it replaced. Terraform plans "+
					"to write them to the new folder.", share))
		} else if seen {
			// Rules seen before stay while their shared folder is missing,
			// which may be a degraded or unmounted volume.
			resp.Diagnostics.AddWarning("Shared folder is unavailable",
				fmt.Sprintf("DSM does not list shared folder %q, so its NFS rules cannot be read. They stay in state unchanged; once "+
					"the shared folder is back, the next plan reads them again. If it is gone for good, remove this resource.", share))

			return
		}

		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, nfsPrivilegesIdentityModel{Share: state.Share})...)
		}

		resp.State.RemoveResource(ctx)

		return
	}

	setState(ctx, &resp.State, resp.Identity, share, *sh.UUID, rules, &resp.Diagnostics)
}

func (r *nfsPrivilegesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state nfsPrivilegesModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	desired, diags := toRules(ctx, plan.Rules)
	resp.Diagnostics.Append(diags...)

	prior, diags := toRules(ctx, state.Rules)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state, not the plan.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c, share := r.data.Client, state.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	if !found || *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddError("Shared folder is gone or was replaced",
			fmt.Sprintf("DSM no longer lists shared folder %q with the UUID in state. Refresh to see what Terraform plans next.", share))
		return
	}

	current, err := dsmnfs.Load(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
		return
	}

	if !dsmnfs.Equal(current, prior) {
		resp.Diagnostics.AddError("NFS rules changed after the plan",
			fmt.Sprintf("The NFS rules of %q differ from what the plan was made against. Run terraform plan again and review the changes.", share))
		return
	}

	r.write(ctx, share, *sh.UUID, current, desired, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *nfsPrivilegesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state nfsPrivilegesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, share := r.data.Client, state.Share.ValueString()

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder before delete", err)
		return
	}

	// A missing shared folder has no rules left to remove; a recreated one
	// has rules this resource never wrote.
	if !found {
		return
	}

	if *sh.UUID != state.ShareUUID.ValueString() {
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("Shared folder %q has a new UUID; its NFS rules are left as they are.", share))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Removing DSM NFS rules",
		Err:     dsmnfs.Save(ctx, c, share, nil),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rules, err := dsmnfs.Load(ctx, c, share)
			if client.ErrorCode(err) == dsmnfs.CodeNoShare {
				return true, nil
			}

			return len(rules) == 0, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmnfs.CodeNoShare },
		NotStored:   fmt.Sprintf("Shared folder %q still has NFS rules.", share),
	})
}

func (r *nfsPrivilegesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("share"), path.Root("share"), req, resp)
}

// write saves desired unless DSM already shows it, reads DSM back, and puts
// what DSM shows into state, also after a failed write.
func (r *nfsPrivilegesResource) write(ctx context.Context, share, uuid string, current, desired []dsmnfs.Rule,
	state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics,
) {
	c := r.data.Client

	if dsmnfs.Equal(current, desired) {
		setState(ctx, state, identity, share, uuid, current, diags)
		return
	}

	observed, have := current, true

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Writing DSM NFS rules",
		Err:     dsmnfs.Save(ctx, c, share, desired),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rules, err := dsmnfs.Load(ctx, c, share)
			if err != nil {
				return false, err
			}

			observed, have = rules, true

			return dsmnfs.Equal(rules, desired), nil
		},
		NotStored: fmt.Sprintf("DSM accepted the NFS rules of %q, but shows different ones.", share),
	})

	if have {
		setState(ctx, state, identity, share, uuid, observed, diags)
	}
}

func setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, share, uuid string, rules []dsmnfs.Rule, diags *diag.Diagnostics) {
	diags.Append(state.Set(ctx, nfsPrivilegesModel{
		ID:        types.StringValue(share),
		Share:     types.StringValue(share),
		ShareUUID: types.StringValue(uuid),
		Rules:     fromRules(rules),
	})...)

	if identity != nil {
		diags.Append(identity.Set(ctx, nfsPrivilegesIdentityModel{Share: types.StringValue(share)})...)
	}
}
