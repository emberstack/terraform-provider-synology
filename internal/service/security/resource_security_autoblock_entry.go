package security

import (
	"context"
	"net/netip"
	"strings"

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
	_ resource.ResourceWithConfigure      = (*securityAutoBlockEntryResource)(nil)
	_ resource.ResourceWithIdentity       = (*securityAutoBlockEntryResource)(nil)
	_ resource.ResourceWithImportState    = (*securityAutoBlockEntryResource)(nil)
	_ resource.ResourceWithValidateConfig = (*securityAutoBlockEntryResource)(nil)
)

// NewSecurityAutoBlockEntryResource returns the
// synology_security_autoblock_entry resource.
func NewSecurityAutoBlockEntryResource() resource.Resource {
	return &securityAutoBlockEntryResource{}
}

type securityAutoBlockEntryResource struct {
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

func (r *securityAutoBlockEntryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_security_autoblock_entry"
}

func (r *securityAutoBlockEntryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One address on Auto Block's allow list or block list (Control Panel > Security > Protection > Allow/Block " +
			"List). An address on the allow list is never blocked; one on the block list is refused, the address Terraform " +
			"connects from included. Creating refuses an address either list already holds; import it instead. Every change " +
			"replaces the entry. Import with the ID `<list>/<address>`, such as `allow/198.51.100.7`.",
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
				Description: "An IPv4 or IPv6 address, such as `198.51.100.7` or `2001:db8::7`; on the allow list " +
					"also a subnet in CIDR notation, such as `198.51.100.0/24`. Write IPv6 in lower case and compressed, as DSM " +
					"lists it. Ranges and host names are not supported.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"expire_days": schema.Int64Attribute{
				Description: "How many days the entry lasts, 1 to 999. Unset, it never expires. Once " +
					"DSM drops an expired entry, the next apply adds it again for as many days, for as long as it stays in the " +
					"configuration; for a one-off block, remove the resource after it expires. DSM's UI offers it for blocks only. " +
					"Read back from DSM's dates, so an imported entry shows its days.",
				Optional:      true,
				PlanModifiers: []planmodifier.Int64{int64planmodifier.RequiresReplace()},
			},
			"created_at": schema.StringAttribute{
				Description:   "When DSM added the entry (RFC 3339).",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"expires_at": schema.StringAttribute{
				Description:   "When the entry expires (RFC 3339); null when it never does.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *securityAutoBlockEntryResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"list":    identityschema.StringAttribute{Description: "`allow` or `deny`.", RequiredForImport: true},
			"address": identityschema.StringAttribute{Description: "The address or subnet.", RequiredForImport: true},
		},
	}
}

func (r *securityAutoBlockEntryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// checkAddress returns why address cannot go on list, or "". DSM lists an IPv6
// address or subnet in lower case and compressed, whatever was sent, so only
// that spelling reads back as configured. It keeps a subnet's host bits.
func checkAddress(list, address string) string {
	if strings.Contains(address, "/") {
		if list == dsmsecurity.ListDeny {
			return "the block list takes single addresses only"
		}

		p, err := netip.ParsePrefix(address)

		switch {
		case err != nil:
			return "it is not an IPv4 or IPv6 subnet in CIDR notation"
		case p.String() != address:
			return "write it as DSM lists it, " + quote(p.String())
		}

		return ""
	}

	a, err := netip.ParseAddr(address)

	switch {
	case err != nil || a.Zone() != "":
		return "it is not an IPv4 or IPv6 address; ranges and host names are not supported"
	case a.String() != address:
		return "write it as DSM lists it, " + quote(a.String())
	}

	return ""
}

func (r *securityAutoBlockEntryResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m autoBlockEntryModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	list := m.List.ValueString()
	if kit.Known(m.List) && list != dsmsecurity.ListAllow && list != dsmsecurity.ListDeny {
		resp.Diagnostics.AddAttributeError(path.Root("list"), "Invalid list", "list is `allow` or `deny`.")
		return
	}

	if kit.Known(m.Address) && kit.Known(m.List) {
		if why := checkAddress(list, m.Address.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("address"), "Invalid address", quote(m.Address.ValueString())+": "+why+".")
		}
	}

	if kit.Known(m.ExpireDays) && kit.Known(m.List) {
		kit.CheckBetween(&resp.Diagnostics, path.Root("expire_days"), kit.Int64Ptr(m.ExpireDays), 1, 999)
	}
}

// entryState is e as state. DSM sets an entry's expiry exactly its days
// after the entry was added, so expire_days is read back from the dates;
// null for an entry that never expires.
func entryState(e dsmsecurity.Entry) autoBlockEntryModel {
	days := types.Int64Null()
	if created, expires := dsm.Deref(e.CreatedAt), dsm.Deref(e.ExpiresAt); expires > 0 && created > 0 && (expires-created)%86400 == 0 {
		days = types.Int64Value((expires - created) / 86400)
	}

	return autoBlockEntryModel{
		ID:         types.StringValue(e.List + "/" + e.Address),
		List:       types.StringValue(e.List),
		Address:    types.StringValue(e.Address),
		ExpireDays: days,
		CreatedAt:  kit.EpochTime(e.CreatedAt),
		ExpiresAt:  kit.EpochTime(e.ExpiresAt),
	}
}

func setEntryIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, list, address string, diags *diag.Diagnostics) {
	if identity == nil {
		return
	}

	diags.Append(identity.SetAttribute(ctx, path.Root("list"), types.StringValue(list))...)
	diags.Append(identity.SetAttribute(ctx, path.Root("address"), types.StringValue(address))...)
}

func (r *securityAutoBlockEntryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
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
	holder, err := dsmsecurity.HoldingList(ctx, c, address)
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

	// 0 days, as for an unset expire_days, is an entry that never expires.
	writeErr := dsmsecurity.AddEntry(ctx, c, list, address, plan.ExpireDays.ValueInt64())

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

func (r *securityAutoBlockEntryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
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
func (r *securityAutoBlockEntryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	resp.Diagnostics.Append(resp.State.Set(ctx, req.Plan.Raw)...)
}

func (r *securityAutoBlockEntryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state autoBlockEntryModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	list, address := state.List.ValueString(), state.Address.ValueString()

	unlock := dsm.Serialize(c, "autoblock-lists")
	defer unlock()

	// An entry already gone answers CodeNotListed, so the list is not read
	// first: it can be long.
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
func (r *securityAutoBlockEntryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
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
