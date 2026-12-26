package terminal

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmterminal "github.com/emberstack/terraform-provider-synology/internal/dsm/terminal"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// readBackBudget bounds how long a write waits for DSM to show it; a set
// restarts sshd.
const readBackBudget = 60 * time.Second

// group is the setting group's name: the id, identity and import ID.
const group = "terminal"

var (
	_ resource.ResourceWithConfigure      = (*terminalResource)(nil)
	_ resource.ResourceWithIdentity       = (*terminalResource)(nil)
	_ resource.ResourceWithImportState    = (*terminalResource)(nil)
	_ resource.ResourceWithValidateConfig = (*terminalResource)(nil)
)

// NewTerminalResource returns the synology_terminal resource.
func NewTerminalResource() resource.Resource {
	return &terminalResource{}
}

type terminalResource struct {
	data *kit.ProviderData
}

type terminalModel struct {
	ID               types.String `tfsdk:"id"`
	SSHEnabled       types.Bool   `tfsdk:"ssh_enabled"`
	SSHPort          types.Int64  `tfsdk:"ssh_port"`
	TelnetEnabled    types.Bool   `tfsdk:"telnet_enabled"`
	ConsoleForbidden types.Bool   `tfsdk:"console_forbidden"`
	Ciphers          types.Set    `tfsdk:"ssh_ciphers"`
	KexAlgorithms    types.Set    `tfsdk:"ssh_kex_algorithms"`
	MACs             types.Set    `tfsdk:"ssh_macs"`
}

func (r *terminalResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_terminal"
}

// algorithmList is one kind of SSH algorithm: its attribute, and where the
// configuration, DSM's settings and a write hold its names.
type algorithmList struct {
	attribute  string
	configured func(terminalModel) types.Set
	current    func(dsmterminal.Settings) []dsmterminal.Algorithm
	write      func(*dsmterminal.Write, []string)
}

var algorithmLists = []algorithmList{
	{
		"ssh_ciphers",
		func(m terminalModel) types.Set { return m.Ciphers },
		func(s dsmterminal.Settings) []dsmterminal.Algorithm { return s.Ciphers },
		func(w *dsmterminal.Write, names []string) { w.Ciphers = names },
	},
	{
		"ssh_kex_algorithms",
		func(m terminalModel) types.Set { return m.KexAlgorithms },
		func(s dsmterminal.Settings) []dsmterminal.Algorithm { return s.KexAlgorithms },
		func(w *dsmterminal.Write, names []string) { w.KexAlgorithms = names },
	},
	{
		"ssh_macs",
		func(m terminalModel) types.Set { return m.MACs },
		func(s dsmterminal.Settings) []dsmterminal.Algorithm { return s.MACs },
		func(w *dsmterminal.Write, names []string) { w.MACs = names },
	},
}

func algorithms(kind string) schema.SetAttribute {
	return schema.SetAttribute{
		Description: "The SSH " + kind + " sshd offers, by name, such as DSM lists them in Control Panel > Terminal & SNMP > " +
			"Advanced Settings. Every name must be one DSM's sshd knows, and at least one is needed.",
		ElementType:   types.StringType,
		Optional:      true,
		Computed:      true,
		PlanModifiers: []planmodifier.Set{kit.KeepUnset()},
	}
}

func (r *terminalResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "DSM's SSH and Telnet services (Control Panel > Terminal & SNMP > Terminal). The provider does not manage " +
			"console sign-in. A change of the SSH service restarts sshd, which drops open SSH sessions; HTTPS, and so the provider's " +
			"own connection, is not touched. " + kit.SettingsDescription(group),
		Attributes: map[string]schema.Attribute{
			"id": kit.SettingsIDAttribute(group),
			"ssh_enabled": schema.BoolAttribute{
				Description: "Whether the SSH service runs.", Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"ssh_port": schema.Int64Attribute{
				Description: "The port sshd listens on, 1 to 65535. DSM moves the port only while SSH is on: when the same apply turns SSH " +
					"off, the port is moved first; while SSH is off and stays off, a different port is refused, since DSM would accept it " +
					"and keep the old one. DSM keeps the port while SSH is off, and refuses one another service on the NAS uses. Moving it " +
					"drops open SSH sessions, and every SSH client and firewall rule has to follow.",
				Optional: true, Computed: true,
				PlanModifiers: []planmodifier.Int64{kit.KeepUnset()},
			},
			"telnet_enabled": schema.BoolAttribute{
				Description: "Whether the Telnet service runs. It listens on port 23, which DSM does not let you change.",
				Optional:    true, Computed: true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"console_forbidden": schema.BoolAttribute{
				Description:   "Whether DSM refuses sign-in on its serial console, as DSM shows it. Read only.",
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{kit.KeepUnset()},
			},
			"ssh_ciphers":        algorithms("ciphers"),
			"ssh_kex_algorithms": algorithms("key exchange algorithms"),
			"ssh_macs":           algorithms("MAC algorithms"),
		},
	}
}

func (r *terminalResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = kit.SettingsIdentitySchema(group)
}

func (r *terminalResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *terminalResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var m terminalModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &m)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if kit.Known(m.SSHPort) {
		if n := m.SSHPort.ValueInt64(); n < 1 || n > 65535 {
			resp.Diagnostics.AddAttributeError(path.Root("ssh_port"), "Invalid ssh_port", fmt.Sprintf("A port is between 1 and 65535; got %d.", n))
		}
	}

	for _, l := range algorithmLists {
		if set := l.configured(m); kit.Known(set) && len(set.Elements()) == 0 {
			resp.Diagnostics.AddAttributeError(path.Root(l.attribute), "Empty "+l.attribute, "sshd needs at least one algorithm of each kind.")
		}
	}
}

func toState(ctx context.Context, s dsmterminal.Settings, diags *diag.Diagnostics) terminalModel {
	set := func(names []string) types.Set {
		v, d := types.SetValueFrom(ctx, types.StringType, names)
		diags.Append(d...)

		return v
	}

	return terminalModel{
		ID:               types.StringValue(group),
		SSHEnabled:       types.BoolPointerValue(s.SSHEnabled),
		SSHPort:          types.Int64PointerValue(s.SSHPort),
		TelnetEnabled:    types.BoolPointerValue(s.TelnetEnabled),
		ConsoleForbidden: types.BoolPointerValue(s.ConsoleForbidden),
		Ciphers:          set(dsmterminal.InUse(s.Ciphers)),
		KexAlgorithms:    set(dsmterminal.InUse(s.KexAlgorithms)),
		MACs:             set(dsmterminal.InUse(s.MACs)),
	}
}

// wanted is the configuration in DSM's terms: nil for a setting it leaves
// unset, and the lists by attribute.
type wanted struct {
	ssh, telnet *bool
	port        *int64
	lists       map[string][]string
}

func want(ctx context.Context, m terminalModel, diags *diag.Diagnostics) wanted {
	w := wanted{
		ssh: m.SSHEnabled.ValueBoolPointer(), telnet: m.TelnetEnabled.ValueBoolPointer(), port: m.SSHPort.ValueInt64Pointer(),
		lists: map[string][]string{},
	}

	for _, l := range algorithmLists {
		if set := l.configured(m); kit.Known(set) {
			w.lists[l.attribute] = kit.SetStrings(ctx, set, diags)
		}
	}

	return w
}

// shows reports whether s shows every configured setting.
func (w wanted) shows(s dsmterminal.Settings) bool {
	if kit.Differs(w.ssh, s.SSHEnabled) || kit.Differs(w.port, s.SSHPort) || kit.Differs(w.telnet, s.TelnetEnabled) {
		return false
	}

	for _, l := range algorithmLists {
		if names, ok := w.lists[l.attribute]; ok && !slices.Equal(dsmterminal.InUse(l.current(s)), names) {
			return false
		}
	}

	return true
}

// write builds the sets of the settings that differ, none when nothing does.
// It refuses names DSM's sshd does not know, and a port change while SSH is
// off and stays off, which DSM would acknowledge and ignore.
func (w wanted) write(cur dsmterminal.Settings) ([]dsmterminal.Write, error) {
	out, changed, err := w.diff(cur)
	if err != nil || !changed {
		return nil, err
	}

	sets, ok := dsmterminal.Order(cur, out)
	if !ok {
		return nil, kit.Problemf("DSM moves the SSH port only while SSH is on, and SSH is off and stays off: DSM would accept port %d "+
			"and keep %d. Set ssh_enabled = true to move the port, or leave ssh_port unset", *w.port, *cur.SSHPort)
	}

	return sets, nil
}

// diff builds one set of the settings that differ.
func (w wanted) diff(cur dsmterminal.Settings) (dsmterminal.Write, bool, error) {
	var out dsmterminal.Write

	changed := false

	if kit.Differs(w.ssh, cur.SSHEnabled) {
		out.SSHEnabled, changed = w.ssh, true
	}

	if kit.Differs(w.port, cur.SSHPort) {
		out.SSHPort, changed = w.port, true
	}

	if kit.Differs(w.telnet, cur.TelnetEnabled) {
		out.TelnetEnabled, changed = w.telnet, true
	}

	for _, l := range algorithmLists {
		names, ok := w.lists[l.attribute]
		if !ok {
			continue
		}

		known := dsmterminal.Names(l.current(cur))
		for _, n := range names {
			if !slices.Contains(known, n) {
				return out, false, kit.Problemf("DSM's sshd does not know %q in %s; it knows %s", n, l.attribute, strings.Join(known, ", "))
			}
		}

		if !slices.Equal(dsmterminal.InUse(l.current(cur)), names) {
			l.write(&out, names)

			changed = true
		}
	}

	return out, changed, nil
}

func (r *terminalResource) apply(ctx context.Context, config terminalModel, state *tfsdk.State, identity *tfsdk.ResourceIdentity, diags *diag.Diagnostics) {
	w := want(ctx, config, diags)
	if diags.HasError() {
		return
	}

	c := r.data.Client

	s, ok := kit.ApplySettings(ctx, diags, kit.SettingsWrite[dsmterminal.Settings]{
		Kind:   "terminal settings",
		Budget: r.data.Budget(readBackBudget),
		Lock:   func() func() { return dsm.Serialize(c, group) },
		Read:   func(ctx context.Context) (dsmterminal.Settings, error) { return dsmterminal.Get(ctx, c) },
		Write: func(ctx context.Context, cur dsmterminal.Settings) (bool, error) {
			sets, err := w.write(cur)
			if err != nil {
				return false, err
			}

			for _, s := range sets {
				if err := dsmterminal.Set(ctx, c, s); err != nil {
					return true, err
				}
			}

			return len(sets) > 0, nil
		},
		Shows: w.shows,
	})
	if !ok {
		return
	}

	m := toState(ctx, s, diags)
	diags.Append(state.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, identity, group, diags)
}

func (r *terminalResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var config terminalModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *terminalResource) Read(ctx context.Context, _ resource.ReadRequest, resp *resource.ReadResponse) {
	s, err := dsmterminal.Get(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM terminal settings", err)
		return
	}

	m := toState(ctx, s, &resp.Diagnostics)
	resp.Diagnostics.Append(resp.State.Set(ctx, &m)...)
	kit.SetSettingsIdentity(ctx, resp.Identity, group, &resp.Diagnostics)
}

func (r *terminalResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var config terminalModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)
	if resp.Diagnostics.HasError() {
		return
	}

	r.apply(ctx, config, &resp.State, resp.Identity, &resp.Diagnostics)
}

func (r *terminalResource) Delete(context.Context, resource.DeleteRequest, *resource.DeleteResponse) {
}

func (r *terminalResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	kit.ImportSettings(ctx, group, req, resp)
}
