package nfsprivilege

import (
	"context"
	"fmt"
	"slices"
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
	dsmnfsprivilege "github.com/emberstack/terraform-provider-synology/internal/dsm/nfsprivilege"
	dsmshare "github.com/emberstack/terraform-provider-synology/internal/dsm/share"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a read-back waits for DSM to show NFS rules.
const readBackBudget = 30 * time.Second

var (
	_ resource.ResourceWithConfigure      = (*shareNFSPrivilegesResource)(nil)
	_ resource.ResourceWithImportState    = (*shareNFSPrivilegesResource)(nil)
	_ resource.ResourceWithIdentity       = (*shareNFSPrivilegesResource)(nil)
	_ resource.ResourceWithValidateConfig = (*shareNFSPrivilegesResource)(nil)
)

// NewShareNFSPrivilegesResource returns the synology_share_nfs_privileges
// resource.
func NewShareNFSPrivilegesResource() resource.Resource {
	return &shareNFSPrivilegesResource{}
}

type shareNFSPrivilegesResource struct {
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

func (r *shareNFSPrivilegesResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_share_nfs_privileges"
}

func (r *shareNFSPrivilegesResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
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
							"`192.0.2.0/255.255.255.0`, a host name, a wildcard such as `*.example.com` or `192.0.2.*`, or a netgroup such as `@hosts`. DSM stores a name " +
							"or address it cannot use without an error.",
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

func (r *shareNFSPrivilegesResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"share": identityschema.StringAttribute{Description: "Shared folder name.", RequiredForImport: true},
		},
	}
}

func (r *shareNFSPrivilegesResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *shareNFSPrivilegesResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	// The rules are read as a list value: the list, a rule or a value in it
	// may be unknown until apply, and each check is skipped while its input
	// is.
	var list types.List
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("rules"), &list)...)

	if resp.Diagnostics.HasError() || !kit.Known(list) {
		return
	}

	rules := make([]ruleModel, len(list.Elements()))

	for i, element := range list.Elements() {
		object, ok := element.(types.Object)
		if !ok || !kit.Known(object) {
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

		if v := rule.Client; kit.Known(v) {
			if why := clientProblem(v.ValueString()); why != "" {
				resp.Diagnostics.AddAttributeError(at.AtName("client"), "Invalid client", fmt.Sprintf("Client %q %s.", v.ValueString(), why))
			}
		}

		if v := rule.Access; kit.Known(v) && accessNames[v.ValueString()] == "" {
			resp.Diagnostics.AddAttributeError(at.AtName("access"), "Invalid access", "Set access to read_only or read_write.")
		}

		if v := rule.Squash; kit.Known(v) && squashNames[v.ValueString()] == "" {
			resp.Diagnostics.AddAttributeError(at.AtName("squash"), "Invalid squash",
				"Set squash to none, root_to_admin, root_to_guest, all_to_admin or all_to_guest.")
		}

		if v := rule.Security; kit.Known(v) {
			if len(v.Elements()) == 0 {
				resp.Diagnostics.AddAttributeError(at.AtName("security"), "No security flavour", "Name at least one security flavour.")
			}

			for _, element := range v.Elements() {
				s, ok := element.(types.String)
				if !ok || !kit.Known(s) {
					continue
				}

				if !slices.Contains(securityNames, s.ValueString()) {
					resp.Diagnostics.AddAttributeError(at.AtName("security"), "Invalid security flavour",
						fmt.Sprintf("%q is not one of sys, krb5, krb5i, krb5p.", s.ValueString()))
				}
			}
		}
	}
}

func (r *shareNFSPrivilegesResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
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

	current, err := dsmnfsprivilege.Load(ctx, c, share)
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

func (r *shareNFSPrivilegesResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state nfsPrivilegesModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c, share := r.data.Client, state.Share.ValueString()
	seen := kit.Known(state.ShareUUID)

	remove := func() {
		if resp.Identity != nil {
			resp.Diagnostics.Append(resp.Identity.Set(ctx, nfsPrivilegesIdentityModel{Share: state.Share})...)
		}

		resp.State.RemoveResource(ctx)
	}

	sh, found, err := dsmshare.Find(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM shared folder", err)
		return
	}

	var rules []dsmnfsprivilege.Rule
	if found {
		rules, err = dsmnfsprivilege.Load(ctx, c, share)

		switch {
		case client.ErrorCode(err) == dsmnfsprivilege.CodeNoShare:
			found = false
		case err != nil:
			kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
			return
		}
	}

	switch {
	case !found && seen:
		// Rules seen before stay while their shared folder is missing, which
		// may be on a degraded or unmounted volume.
		resp.Diagnostics.AddWarning("Shared folder is unavailable",
			fmt.Sprintf("DSM does not list shared folder %q, so its NFS rules cannot be read. They stay in state unchanged; once "+
				"the shared folder is back, the next plan reads them again. If it is gone for good, remove this resource.", share))
		return
	case !found:
		remove()
		return
	case seen && *sh.UUID != state.ShareUUID.ValueString():
		resp.Diagnostics.AddWarning("Shared folder was recreated",
			fmt.Sprintf("Shared folder %q has a new UUID, so the NFS rules in state belonged to the folder it replaced. Terraform plans "+
				"to write them to the new folder.", share))
		remove()

		return
	}

	setState(ctx, &resp.State, resp.Identity, share, *sh.UUID, rules, &resp.Diagnostics)
}

func (r *shareNFSPrivilegesResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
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

	current, err := dsmnfsprivilege.Load(ctx, c, share)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM NFS rules", err)
		return
	}

	if !dsmnfsprivilege.Equal(current, prior) {
		resp.Diagnostics.AddError("NFS rules changed after the plan",
			fmt.Sprintf("The NFS rules of %q differ from what the plan was made against. Run terraform plan again and review the changes.", share))
		return
	}

	r.write(ctx, share, *sh.UUID, current, desired, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *shareNFSPrivilegesResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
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
		Err:     dsmnfsprivilege.Save(ctx, c, share, nil),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rules, err := dsmnfsprivilege.Load(ctx, c, share)
			if client.ErrorCode(err) == dsmnfsprivilege.CodeNoShare {
				return true, nil
			}

			return len(rules) == 0, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmnfsprivilege.CodeNoShare },
		NotStored:   fmt.Sprintf("Shared folder %q still has NFS rules.", share),
	})
}

func (r *shareNFSPrivilegesResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("share"), path.Root("share"), req, resp)
}

// write saves desired unless DSM already shows it, reads DSM back, and puts
// what DSM shows into state, also after a failed write.
func (r *shareNFSPrivilegesResource) write(ctx context.Context, share, uuid string, current, desired []dsmnfsprivilege.Rule,
	state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics,
) {
	c := r.data.Client

	if dsmnfsprivilege.Equal(current, desired) {
		setState(ctx, state, identity, share, uuid, current, diags)
		return
	}

	observed := current

	kit.Settle(ctx, diags, kit.Write{
		Summary: "Writing DSM NFS rules",
		Err:     dsmnfsprivilege.Save(ctx, c, share, desired),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rules, err := dsmnfsprivilege.Load(ctx, c, share)
			if err != nil {
				return false, err
			}

			observed = rules

			return dsmnfsprivilege.Equal(rules, desired), nil
		},
		NotStored: fmt.Sprintf("DSM accepted the NFS rules of %q, but shows different ones.", share),
	})

	setState(ctx, state, identity, share, uuid, observed, diags)
}

func setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, share, uuid string, rules []dsmnfsprivilege.Rule, diags *diag.Diagnostics) {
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
