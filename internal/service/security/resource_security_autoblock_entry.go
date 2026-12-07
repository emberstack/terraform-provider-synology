package security

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmsecurity "github.com/emberstack/terraform-provider-synology/internal/dsm/security"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*autoBlockEntryResource)(nil)
	_ resource.ResourceWithIdentity       = (*autoBlockEntryResource)(nil)
	_ resource.ResourceWithImportState    = (*autoBlockEntryResource)(nil)
	_ resource.ResourceWithValidateConfig = (*autoBlockEntryResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*autoBlockEntryResource)(nil)
)

// NewSecurityAutoBlockEntryResource returns the
// synology_security_autoblock_entry resource.
func NewSecurityAutoBlockEntryResource() resource.Resource {
	return &autoBlockEntryResource{}
}

type autoBlockEntryResource struct {
	data *kit.ProviderData
}

type autoBlockEntryModel struct {
	ID         types.String `tfsdk:"id"`
	List       types.String `tfsdk:"list"`
	Address    types.String `tfsdk:"address"`
	ExpireDays types.Int64  `tfsdk:"expire_days"`
	CreatedAt  types.String `tfsdk:"created_at"`
	ExpiresAt  types.String `tfsdk:"expires_at"`
}

func (r *autoBlockEntryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_autoblock_entry"
}

func (r *autoBlockEntryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One address on Auto Block's allow list or block list (Control Panel > Security > Protection > Allow/Block " +
			"List). An address on the allow list is never blocked; one on the block list is refused. A block of an address the " +
			"provider's account is signed in to DSM from is refused, at plan time and again at apply, so that Terraform does not " +
			"cut itself off; when DSM does not show where the provider's session comes from, the plan warns instead. Creating refuses an " +
			"address either list already holds; import it instead. Every change replaces the entry. Import with the ID " +
			"`<list>/<address>`, such as `allow/198.51.100.7`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "`<list>/<address>`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"list": schema.StringAttribute{
				Description:   "`allow` or `deny` (the block list).",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"address": schema.StringAttribute{
				Description: "An IPv4 or IPv6 address in canonical form, such as `198.51.100.7` or `2001:db8::7`; on the allow list " +
					"also a subnet in CIDR notation, such as `198.51.100.0/24`. Ranges and host names are not supported.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"expire_days": schema.Int64Attribute{
				Description: "For the block list: how many days the block lasts, 1 to 999. Unset, the block never expires. Not " +
					"allowed on the allow list. Read back from DSM's dates, so an imported block shows its days.",
				Optional:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"created_at": schema.StringAttribute{
				Description:   "When DSM added the entry (RFC 3339).",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expires_at": schema.StringAttribute{
				Description:   "When the block expires (RFC 3339); null when it never does.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *autoBlockEntryResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"list":    identityschema.StringAttribute{Description: "`allow` or `deny`.", RequiredForImport: true},
			"address": identityschema.StringAttribute{Description: "The address or subnet.", RequiredForImport: true},
		},
	}
}

func (r *autoBlockEntryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// checkAddress returns why address cannot go on list, or "". DSM lists an
// address as it was sent, so only canonical forms are taken: they read back
// as configured.
func checkAddress(list, address string) string {
	if strings.Contains(address, "/") {
		p, err := netip.ParsePrefix(address)

		switch {
		case list == dsmsecurity.ListDeny:
			return "the block list takes single addresses only"
		case err != nil:
			return "it is not an IPv4 or IPv6 subnet in CIDR notation"
		case p.Masked().String() != address:
			return "write it in canonical form, " + quote(p.Masked().String())
		}

		return ""
	}

	a, err := netip.ParseAddr(address)

	switch {
	case err != nil || a.Zone() != "":
		return "it is not an IPv4 or IPv6 address; ranges and host names are not supported"
	case a.String() != address:
		return "write it in canonical form, " + quote(a.String())
	}

	return ""
}

func (r *autoBlockEntryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m autoBlockEntryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	list := m.List.ValueString()
	if known(m.List) && list != dsmsecurity.ListAllow && list != dsmsecurity.ListDeny {
		resp.Diagnostics.AddAttributeError(path.Root("list"), "Invalid list", "list is `allow` or `deny`.")
		return
	}

	if known(m.Address) && known(m.List) {
		if why := checkAddress(list, m.Address.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid address", quote(m.Address.ValueString())+": "+why+".")
		}
	}

	if known(m.ExpireDays) && known(m.List) {
		if list == dsmsecurity.ListAllow {
			resp.Diagnostics.AddAttributeError(path.Root("expire_days"), "expire_days on the allow list", "Only blocks expire; remove expire_days.")
		} else {
			checkRange(&resp.Diagnostics, "expire_days", m.ExpireDays, 1, 999)
		}
	}
}

// ModifyPlan refuses a block of the address the provider reaches DSM from,
// and warns when DSM does not show it.
func (r *autoBlockEntryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.data == nil || req.Plan.Raw.IsNull() || req.Plan.Raw.Equal(req.State.Raw) {
		return
	}

	var plan autoBlockEntryModel
	if resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...); resp.Diagnostics.HasError() {
		return
	}

	if !known(plan.List) || plan.List.ValueString() != dsmsecurity.ListDeny || !known(plan.Address) {
		return
	}

	r.checkOwnAddress(ctx, plan.Address.ValueString(), true, &resp.Diagnostics)
}

// checkOwnAddress refuses a block of address when it covers an address DSM
// shows the provider's account signed in from. When DSM shows none, or cannot
// be read, it warns if warn is set, as at plan time.
func (r *autoBlockEntryResource) checkOwnAddress(ctx context.Context, address string, warn bool, diags *diag.Diagnostics) {
	c := r.data.Client

	own, err := dsmsecurity.SessionAddresses(ctx, c, c.Username())
	if (err != nil || len(own) == 0) && warn {
		diags.AddAttributeWarning(path.Root("address"), "Cannot tell where the provider reaches DSM from",
			"DSM's list of current connections does not show where the provider's account is signed in from, so the provider "+
				"cannot check that blocking "+quote(address)+" leaves Terraform able to reach DSM. Make sure it is not the address "+
				"Terraform connects from.")

		return
	}

	for _, a := range own {
		if covers(address, a) {
			diags.AddAttributeError(path.Root("address"), "Block of the provider's own address",
				"DSM shows the provider's account signed in from "+quote(address)+": blocking it would cut Terraform off from DSM. "+
					"Block it in Control Panel > Security > Protection from another address if that is what you want.")

			return
		}
	}
}

// covers reports whether address, an address or a subnet, takes in a.
func covers(address string, a netip.Addr) bool {
	if p, err := netip.ParsePrefix(address); err == nil {
		return p.Contains(a) || p.Contains(netip.AddrFrom16(a.As16()))
	}

	b, err := netip.ParseAddr(address)

	return err == nil && b.Unmap() == a.Unmap()
}

func epoch(v *int64) types.String {
	if v == nil || *v == 0 {
		return types.StringNull()
	}

	return types.StringValue(time.Unix(*v, 0).UTC().Format(time.RFC3339))
}

// entryState is e as state. DSM sets a block's expiry exactly its days
// after the block was added, so expire_days is read back from the dates;
// null for an entry that never expires.
func entryState(e dsmsecurity.Entry) autoBlockEntryModel {
	days := types.Int64Null()
	if created, expires := deref(e.CreatedAt), deref(e.ExpiresAt); expires > 0 && created > 0 && (expires-created)%86400 == 0 {
		days = types.Int64Value((expires - created) / 86400)
	}

	return autoBlockEntryModel{
		ID:         types.StringValue(e.List + "/" + e.Address),
		List:       types.StringValue(e.List),
		Address:    types.StringValue(e.Address),
		ExpireDays: days,
		CreatedAt:  epoch(e.CreatedAt),
		ExpiresAt:  epoch(e.ExpiresAt),
	}
}

func setEntryIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, list, address string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root("list"), types.StringValue(list))...)
	diags.Append(identity.SetAttribute(ctx, path.Root("address"), types.StringValue(address))...)
}

func (r *autoBlockEntryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan autoBlockEntryModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	list, address := plan.List.ValueString(), plan.Address.ValueString()

	unlock := dsm.Serialize(c, "autoblock-lists")
	defer unlock()

	// Never adopt: an address either list holds is refused, as DSM's own
	// dialog does.
	holder, err := dsmsecurity.ListOf(ctx, c, address)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Auto Block lists before create", err)
		return
	}

	if holder != "" {
		resp.Diagnostics.AddAttributeError(path.Root("address"), "Address already listed",
			"Auto Block's "+holder+" list already holds "+quote(address)+". Import it with an import block (ID "+quote(holder+"/"+address)+
				"), or remove it in Control Panel > Security > Protection first.")

		return
	}

	// The plan checked the provider's own address already; it may have
	// changed since.
	if list == dsmsecurity.ListDeny {
		if r.checkOwnAddress(ctx, address, false, &resp.Diagnostics); resp.Diagnostics.HasError() {
			return
		}
	}

	days := int64(0)
	if known(plan.ExpireDays) {
		days = plan.ExpireDays.ValueInt64()
	}

	writeErr := dsmsecurity.AddEntry(ctx, c, list, address, days)

	var entry dsmsecurity.Entry

	done := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Adding DSM Auto Block entry",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			e, found, err := dsmsecurity.FindEntry(ctx, c, list, address)
			entry = e

			return found, err
		},
		NotStored: "DSM acknowledged adding " + quote(address) + " to the " + list + " list, but does not list it. Nothing was " +
			"saved; check Control Panel > Security > Protection.",
	})
	if !done {
		return
	}

	m := entryState(entry)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	setEntryIdentity(ctx, resp.Identity, list, address, &resp.Diagnostics)
}

func (r *autoBlockEntryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var prior autoBlockEntryModel

	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	list, address := prior.List.ValueString(), prior.Address.ValueString()

	entry, found, err := dsmsecurity.FindEntry(ctx, r.data.Client, list, address)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Auto Block entry", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	m := entryState(entry)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	setEntryIdentity(ctx, resp.Identity, list, address, &resp.Diagnostics)
}

// Update never runs: every configurable attribute replaces the entry.
func (r *autoBlockEntryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.Append(resp.State.Set(ctx, req.Plan.Raw)...)
}

func (r *autoBlockEntryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state autoBlockEntryModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	list, address := state.List.ValueString(), state.Address.ValueString()

	unlock := dsm.Serialize(c, "autoblock-lists")
	defer unlock()

	_, found, err := dsmsecurity.FindEntry(ctx, c, list, address)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Auto Block entry before delete", err)
		return
	}

	if !found {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Removing DSM Auto Block entry",
		Err:     dsmsecurity.RemoveEntry(ctx, c, list, address),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmsecurity.FindEntry(ctx, c, list, address)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmsecurity.CodeNotListed },
		NotStored:   "DSM acknowledged removing " + quote(address) + " from the " + list + " list, but still lists it.",
	})
}

// ImportState takes `<list>/<address>`, or the identity.
func (r *autoBlockEntryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	list, address, ok := strings.Cut(req.ID, "/")

	if req.ID == "" && req.Identity != nil {
		var l, a types.String

		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("list"), &l)...)
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("address"), &a)...)
		if resp.Diagnostics.HasError() {
			return
		}

		list, address, ok = l.ValueString(), a.ValueString(), true
	}

	if !ok || (list != dsmsecurity.ListAllow && list != dsmsecurity.ListDeny) || checkAddress(list, address) != "" {
		resp.Diagnostics.AddError("Invalid import ID", "Import an Auto Block entry with the ID `<list>/<address>`, where list is "+
			"`allow` or `deny`, such as `allow/198.51.100.7`; got "+quote(req.ID)+".")

		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(list+"/"+address))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("list"), types.StringValue(list))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("address"), types.StringValue(address))...)
	setEntryIdentity(ctx, resp.Identity, list, address, &resp.Diagnostics)
}
