package appportal

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmappportal "github.com/emberstack/terraform-provider-synology/internal/dsm/appportal"
	dsmwebdsm "github.com/emberstack/terraform-provider-synology/internal/dsm/webdsm"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*reverseProxyResource)(nil)
	_ resource.ResourceWithImportState    = (*reverseProxyResource)(nil)
	_ resource.ResourceWithIdentity       = (*reverseProxyResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*reverseProxyResource)(nil)
	_ resource.ResourceWithValidateConfig = (*reverseProxyResource)(nil)
)

// NewAppPortalReverseProxyResource returns the
// synology_appportal_reverse_proxy resource.
func NewAppPortalReverseProxyResource() resource.Resource {
	return &reverseProxyResource{}
}

type reverseProxyResource struct {
	data *kit.ProviderData
}

type reverseProxyModel struct {
	ID                       types.String `tfsdk:"id"`
	Description              types.String `tfsdk:"description"`
	Source                   types.Object `tfsdk:"source"`
	Destination              types.Object `tfsdk:"destination"`
	HSTS                     types.Bool   `tfsdk:"hsts"`
	AccessControlProfileID   types.String `tfsdk:"access_control_profile_id"`
	CustomHeaders            types.List   `tfsdk:"custom_headers"`
	ConnectTimeout           types.Int64  `tfsdk:"connect_timeout"`
	SendTimeout              types.Int64  `tfsdk:"send_timeout"`
	ReadTimeout              types.Int64  `tfsdk:"read_timeout"`
	HTTPVersion              types.String `tfsdk:"http_version"`
	UseDestinationErrorPages types.Bool   `tfsdk:"use_destination_error_pages"`
}

type endpointModel struct {
	Protocol types.String `tfsdk:"protocol"`
	Hostname types.String `tfsdk:"hostname"`
	Port     types.Int64  `tfsdk:"port"`
}

type headerModel struct {
	Name  types.String `tfsdk:"name"`
	Value types.String `tfsdk:"value"`
}

type reverseProxyIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

func (r *reverseProxyResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_appportal_reverse_proxy"
}

func endpointSchema(what string, hostRequired bool) schema.SingleNestedAttribute {
	hostDescription := "Host name or IP address, in lower case."
	if !hostRequired {
		hostDescription = "Host name the rule answers for, in lower case, such as `app.example.com`, or `*.example.com` for every name " +
			"below a domain. Null answers every host, which DSM allows only on a port other than 80 and 443."
	}

	return schema.SingleNestedAttribute{
		Description: what,
		Required:    true,
		Attributes: map[string]schema.Attribute{
			"protocol": schema.StringAttribute{
				Description: "`http` or `https`.",
				Required:    true,
				Validators:  []validator.String{oneOf{"http", "https"}},
			},
			"hostname": schema.StringAttribute{
				Description: hostDescription,
				Required:    hostRequired,
				Optional:    !hostRequired,
			},
			"port": schema.Int64Attribute{
				Description: "Port, 1-65535.",
				Required:    true,
				Validators:  []validator.Int64{between{1, 65535}},
			},
		},
	}
}

func (r *reverseProxyResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	timeout := func(what string) schema.Int64Attribute {
		return schema.Int64Attribute{
			Description: what + " timeout towards the destination, in seconds, 1-86400. Defaults to 60.",
			Optional:    true,
			Computed:    true,
			Default:     int64default.StaticInt64(60),
			Validators:  []validator.Int64{between{1, 86400}},
		}
	}

	resp.Schema = schema.Schema{
		Description: "A reverse proxy rule of DSM's Login Portal (Control Panel > Login Portal > Advanced > Reverse Proxy): DSM's web " +
			"server answers requests for the source and forwards them to the destination. DSM keeps each source host and port to one " +
			"rule; the provider also keeps descriptions unique, and refuses to create a rule whose source or description another rule " +
			"has (import it instead). The provider refuses, at plan time, a source on a port DSM serves its own web interface and Web " +
			"API on, on DSM's custom domain on port 80 or 443, or on the provider's own endpoint (its host and port, or every host on its port), so a rule " +
			"can never take the requests meant for DSM. An HTTPS rule is served with the " +
			"certificate bound to it, by default DSM's default certificate; bind another with `synology_certificate_service_binding`, " +
			"whose service is `ReverseProxy/<id>`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's UUID for the rule.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"description": schema.StringAttribute{
				Description: "The rule's description, unique among reverse proxy rules.",
				Required:    true,
				Validators:  []validator.String{lengthBetween{1, 128}},
			},
			"source":      endpointSchema("Where DSM answers: protocol, host name and port.", false),
			"destination": endpointSchema("Where DSM forwards requests: protocol, host name or address, and port.", true),
			"hsts": schema.BoolAttribute{
				Description: "Whether DSM sends HTTP Strict Transport Security for an `https` source. Defaults to false.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"access_control_profile_id": schema.StringAttribute{
				Description: "The access control profile that decides which clients may use the rule, such as a " +
					"`synology_appportal_access_control_profile`'s `id`; null allows every client.",
				Optional: true,
			},
			"custom_headers": schema.ListNestedAttribute{
				Description: "Headers DSM sets on requests it forwards, in order. Names must differ, compared without case. For " +
					"WebSocket, set `Upgrade` to `$http_upgrade` and `Connection` to `$connection_upgrade`. Defaults to none.",
				Optional: true,
				Computed: true,
				Default:  listdefault.StaticValue(types.ListValueMust(types.ObjectType{AttrTypes: headerTypes}, nil)),
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"name":  schema.StringAttribute{Description: "Header name.", Required: true},
						"value": schema.StringAttribute{Description: "Header value; nginx variables such as `$host` are expanded.", Required: true},
					},
				},
			},
			"connect_timeout": timeout("Connect"),
			"send_timeout":    timeout("Send"),
			"read_timeout":    timeout("Read"),
			"http_version": schema.StringAttribute{
				Description: "HTTP version DSM speaks to the destination: `1.0` or `1.1`. Defaults to `1.1`.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("1.1"),
				Validators:  []validator.String{oneOf{"1.0", "1.1"}},
			},
			"use_destination_error_pages": schema.BoolAttribute{
				Description: "Whether clients see the destination's own error pages; false shows DSM's. Defaults to true.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
		},
	}
}

func (r *reverseProxyResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's UUID for the rule.", RequiredForImport: true},
		},
	}
}

func (r *reverseProxyResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

// endpointOf reads an endpoint object; false while any part is unknown.
func endpointOf(ctx context.Context, v types.Object, diags *diag.Diagnostics) (endpointModel, bool) {
	var e endpointModel
	if !known(v) {
		return e, false
	}

	diags.Append(v.As(ctx, &e, defaultAs)...)

	return e, !e.Protocol.IsUnknown() && !e.Hostname.IsUnknown() && !e.Port.IsUnknown()
}

func headersOf(ctx context.Context, v types.List, diags *diag.Diagnostics) ([]headerModel, bool) {
	var hs []headerModel
	if !known(v) {
		return nil, false
	}

	diags.Append(v.ElementsAs(ctx, &hs, false)...)

	for _, h := range hs {
		if h.Name.IsUnknown() || h.Value.IsUnknown() {
			return hs, false
		}
	}

	return hs, true
}

func (r *reverseProxyResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config reverseProxyModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	src, srcKnown := endpointOf(ctx, config.Source, &resp.Diagnostics)
	dst, dstKnown := endpointOf(ctx, config.Destination, &resp.Diagnostics)

	for _, e := range []struct {
		name string
		v    endpointModel
		ok   bool
	}{{"source", src, srcKnown}, {"destination", dst, dstKnown}} {
		if known(e.v.Hostname) {
			if why := checkHost(e.v.Hostname.ValueString()); why != "" {
				resp.Diagnostics.AddAttributeError(path.Root(e.name).AtName("hostname"), "Invalid host name", e.name+" hostname "+why+".")
			}
		}
	}

	if srcKnown {
		port := src.Port.ValueInt64()

		if (src.Hostname.IsNull() || loopback(src.Hostname.ValueString())) && (port == 80 || port == 443) {
			resp.Diagnostics.AddAttributeError(path.Root("source").AtName("port"), "Port reserved for named hosts",
				"DSM keeps ports 80 and 443 for rules with a host name: set source.hostname, or use another port.")
		}

		if src.Protocol.ValueString() != "https" && known(config.HSTS) && config.HSTS.ValueBool() {
			resp.Diagnostics.AddAttributeError(path.Root("hsts"), "HSTS needs an HTTPS source", "Set hsts only with source.protocol = \"https\".")
		}
	}

	if srcKnown && dstKnown && src.Port.ValueInt64() == dst.Port.ValueInt64() &&
		(strings.EqualFold(src.Hostname.ValueString(), dst.Hostname.ValueString()) || (src.Hostname.IsNull() && loopback(dst.Hostname.ValueString()))) {
		resp.Diagnostics.AddAttributeError(path.Root("destination"), "Destination is the source", "A rule cannot forward requests to its own source.")
	}

	if headers, ok := headersOf(ctx, config.CustomHeaders, &resp.Diagnostics); ok {
		seen := map[string]bool{}

		for i, h := range headers {
			name := strings.ToLower(h.Name.ValueString())
			if seen[name] {
				resp.Diagnostics.AddAttributeError(path.Root("custom_headers").AtListIndex(i).AtName("name"), "Duplicate header",
					fmt.Sprintf("Header %q is set twice; DSM compares names without case.", h.Name.ValueString()))
			}

			seen[name] = true
		}
	}

	if v := config.Description; known(v) && strings.TrimSpace(v.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("description"), "Empty description", "Set a description that is not only spaces.")
	}
}

func (r *reverseProxyResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.data == nil {
		return
	}

	var plan reverseProxyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	self := ""
	if !req.State.Raw.IsNull() {
		var state reverseProxyModel
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
		self = state.ID.ValueString()

		if resp.Diagnostics.HasError() || req.Plan.Raw.Equal(req.State.Raw) {
			return
		}
	}

	c := r.data.Client

	src, srcKnown := endpointOf(ctx, plan.Source, &resp.Diagnostics)
	if srcKnown {
		web, err := readWeb(ctx, c)
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading where DSM serves itself", err)
			return
		}

		if why := sourceProblem(web, c.Endpoint(), src.Hostname.ValueStringPointer(), src.Port.ValueInt64()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("source"), "Source would take DSM's own requests", why)
			return
		}
	}

	// A new rule's description and source are checked when it is created:
	// at plan time a rule this apply replaces still holds them.
	if self == "" {
		r.checkProfile(ctx, c, plan, &resp.Diagnostics)
		return
	}

	r.checkConflicts(ctx, c, plan, self, &resp.Diagnostics)
}

// checkConflicts reports another rule with the plan's description or source
// (host compared without case), and an access control profile DSM does not
// list.
func (r *reverseProxyResource) checkConflicts(ctx context.Context, c *client.Client, plan reverseProxyModel, self string, diags *diag.Diagnostics) {
	rules, err := dsmappportal.Rules(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM reverse proxy rules", err)
		return
	}

	src, srcKnown := endpointOf(ctx, plan.Source, diags)

	for _, other := range rules {
		if other.UUID == self {
			continue
		}

		if known(plan.Description) && other.Description == plan.Description.ValueString() {
			diags.AddAttributeError(path.Root("description"), "Reverse proxy rule already exists",
				fmt.Sprintf("DSM already has a reverse proxy rule described %q (id %s). Descriptions identify rules, so the provider keeps them "+
					"unique: import that rule with an import block, or choose another description.", other.Description, other.UUID))
		}

		if srcKnown && other.Source.Port == src.Port.ValueInt64() && sameHost(other.Source.Host, src.Hostname.ValueStringPointer()) {
			diags.AddAttributeError(path.Root("source"), "Source is taken",
				fmt.Sprintf("Reverse proxy rule %q (id %s) already answers %s on port %d. Import it with an import block, or choose another source.",
					other.Description, other.UUID, hostText(other.Source.Host), other.Source.Port))
		}
	}

	r.checkProfile(ctx, c, plan, diags)
}

// checkProfile reports an access control profile DSM does not list.
func (r *reverseProxyResource) checkProfile(ctx context.Context, c *client.Client, plan reverseProxyModel, diags *diag.Diagnostics) {
	if !known(plan.AccessControlProfileID) {
		return
	}

	profiles, err := dsmappportal.Profiles(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading DSM access control profiles", err)
		return
	}

	for _, p := range profiles {
		if p.UUID == plan.AccessControlProfileID.ValueString() {
			return
		}
	}

	diags.AddAttributeError(path.Root("access_control_profile_id"), "No such access control profile",
		fmt.Sprintf("DSM lists no access control profile %s; DSM would store the rule with it and apply none.", plan.AccessControlProfileID.ValueString()))
}

func sameHost(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return strings.EqualFold(*a, *b)
}

func hostText(h *string) string {
	if h == nil {
		return "every host"
	}

	return *h
}

// desired builds the rule the plan asks for.
func desired(ctx context.Context, m reverseProxyModel, diags *diag.Diagnostics) dsmappportal.Rule {
	src, _ := endpointOf(ctx, m.Source, diags)
	dst, _ := endpointOf(ctx, m.Destination, diags)
	headers, _ := headersOf(ctx, m.CustomHeaders, diags)

	r := dsmappportal.Rule{
		Description:     m.Description.ValueString(),
		Source:          dsmappportal.Endpoint{Protocol: protocols[src.Protocol.ValueString()], Host: src.Hostname.ValueStringPointer(), Port: src.Port.ValueInt64()},
		Destination:     dsmappportal.Endpoint{Protocol: protocols[dst.Protocol.ValueString()], Host: dst.Hostname.ValueStringPointer(), Port: dst.Port.ValueInt64()},
		HSTS:            m.HSTS.ValueBool(),
		Profile:         m.AccessControlProfileID.ValueStringPointer(),
		Headers:         []dsmappportal.Header{},
		ConnectTimeout:  m.ConnectTimeout.ValueInt64(),
		ReadTimeout:     m.ReadTimeout.ValueInt64(),
		SendTimeout:     m.SendTimeout.ValueInt64(),
		HTTPVersion:     httpVersions[m.HTTPVersion.ValueString()],
		InterceptErrors: !m.UseDestinationErrorPages.ValueBool(),
	}

	for _, h := range headers {
		r.Headers = append(r.Headers, dsmappportal.Header{Name: h.Name.ValueString(), Value: h.Value.ValueString()})
	}

	return r
}

// matches reports whether DSM's rule shows every setting of want.
func matches(got, want dsmappportal.Rule) bool {
	if got.Description != want.Description || got.Source.Protocol != want.Source.Protocol || !got.SameSource(want.Source.Host, want.Source.Port) ||
		got.Destination.Protocol != want.Destination.Protocol || got.Destination.Port != want.Destination.Port ||
		dsmStr(got.Destination.Host) != dsmStr(want.Destination.Host) || got.HSTS != want.HSTS || dsmStr(got.Profile) != dsmStr(want.Profile) ||
		got.ConnectTimeout != want.ConnectTimeout || got.ReadTimeout != want.ReadTimeout || got.SendTimeout != want.SendTimeout ||
		got.HTTPVersion != want.HTTPVersion || got.InterceptErrors != want.InterceptErrors || len(got.Headers) != len(want.Headers) {
		return false
	}

	for i := range got.Headers {
		if got.Headers[i] != want.Headers[i] {
			return false
		}
	}

	return true
}

func dsmStr(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func (r *reverseProxyResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan reverseProxyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	want := desired(ctx, plan, &resp.Diagnostics)

	if !r.safeSource(ctx, c, want, &resp.Diagnostics) {
		return
	}

	// Another rule of this apply must not take the description between the
	// check and the read-back.
	defer dsmappportal.LockRuleSet(c)()

	r.checkConflicts(ctx, c, plan, "", &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	find := func(ctx context.Context) (dsmappportal.Rule, bool, error) {
		rules, err := dsmappportal.Rules(ctx, c)
		if err != nil {
			return dsmappportal.Rule{}, false, err
		}

		for _, rule := range rules {
			if rule.SameSource(want.Source.Host, want.Source.Port) {
				return rule, true, nil
			}
		}

		return dsmappportal.Rule{}, false, nil
	}

	if err := dsmappportal.CreateRule(ctx, c, want); err != nil {
		switch {
		case client.ErrorCode(err) == dsmappportal.CodeSourceTaken:
			resp.Diagnostics.AddAttributeError(path.Root("source"), "Source is taken",
				fmt.Sprintf("A reverse proxy rule for %s on port %d appeared in DSM while this one was being created. The provider never adopts "+
					"an existing rule; import it with an import block instead.", hostText(want.Source.Host), want.Source.Port))
		case client.OutcomeUnknown(err):
			// Read instead of sending the create again.
			if rule, found, readErr := find(ctx); readErr == nil && found && rule.Description == want.Description {
				r.save(ctx, &resp.State, resp.Identity, rule, &resp.Diagnostics)
				kit.LostReply(&resp.Diagnostics, ruleKind, want.Description, false)
			}

			kit.AddError(&resp.Diagnostics, "Creating DSM reverse proxy rule", err)
		default:
			kit.AddError(&resp.Diagnostics, "Creating DSM reverse proxy rule", err)
		}

		return
	}

	var created dsmappportal.Rule

	found, err := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		rule, found, err := find(ctx)
		created = rule

		return found, err
	})
	if err != nil {
		kit.CreatedUnread(&resp.Diagnostics, ruleKind, want.Description, err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("DSM accepted the create, but the reverse proxy rule did not appear",
			fmt.Sprintf("No rule for %s on port %d appeared. Check Control Panel > Login Portal > Advanced > Reverse Proxy.", hostText(want.Source.Host), want.Source.Port))
		return
	}

	r.save(ctx, &resp.State, resp.Identity, created, &resp.Diagnostics)

	if !matches(created, want) {
		kit.NotStored(&resp.Diagnostics, ruleKind, "settings", false)
	}
}

// safeSource re-checks, with every value known, that the rule never takes
// DSM's own requests or the provider's.
func (r *reverseProxyResource) safeSource(ctx context.Context, c *client.Client, want dsmappportal.Rule, diags *diag.Diagnostics) bool {
	web, err := readWeb(ctx, c)
	if err != nil {
		kit.AddError(diags, "Reading where DSM serves itself", err)
		return false
	}

	if why := sourceProblem(web, c.Endpoint(), want.Source.Host, want.Source.Port); why != "" {
		diags.AddAttributeError(path.Root("source"), "Source would take DSM's own requests", why)
		return false
	}

	return true
}

// sourceProblem returns why a rule listening on host:port would take requests
// meant for DSM: those of its own web interface and Web API, or those the
// provider sends through its endpoint. It returns "" for a safe source.
func sourceProblem(web dsmwebdsm.Web, endpoint string, host *string, port int64) string {
	if why := dsmPortProblem(web, host, port); why != "" {
		return why
	}

	return endpointProblem(endpoint, host, port)
}

func (r *reverseProxyResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state reverseProxyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	rule, found, err := dsmappportal.FindRule(ctx, c, id)
	if err == nil && !found {
		// The list carries no total; read once more before forgetting.
		rule, found, err = dsmappportal.FindRule(ctx, c, id)
	}

	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM reverse proxy rule", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	r.save(ctx, &resp.State, resp.Identity, rule, &resp.Diagnostics)
}

func (r *reverseProxyResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state reverseProxyModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Until DSM has been read, an error keeps the prior state.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	id := state.ID.ValueString()
	want := desired(ctx, plan, &resp.Diagnostics)

	if !r.safeSource(ctx, c, want, &resp.Diagnostics) {
		return
	}

	defer dsmappportal.LockRuleSet(c)()

	r.checkConflicts(ctx, c, plan, id, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	current, found, err := dsmappportal.FindRule(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM reverse proxy rule before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("Reverse proxy rule is missing on DSM",
			fmt.Sprintf("DSM no longer lists reverse proxy rule %s. Refresh to see what Terraform plans next.", id))
		return
	}

	last := current

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM reverse proxy rule",
		Err:     dsmappportal.UpdateRule(ctx, c, current, want),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			rule, found, err := dsmappportal.FindRule(ctx, c, id)
			if err != nil || !found {
				return false, err
			}

			last = rule

			return matches(rule, want), nil
		},
		NotStored: fmt.Sprintf("Reverse proxy rule %s reads back differently from the configuration.", id),
	})

	r.save(ctx, &resp.State, resp.Identity, last, &resp.Diagnostics)
}

func (r *reverseProxyResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state reverseProxyModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	if _, found, err := dsmappportal.FindRule(ctx, c, id); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM reverse proxy rule before delete", err)
		return
	} else if !found {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM reverse proxy rule",
		Err:     dsmappportal.DeleteRule(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmappportal.FindRule(ctx, c, id)
			return !found, err
		},
		NotStored: fmt.Sprintf("Reverse proxy rule %s is still listed.", id),
	})
}

func (r *reverseProxyResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("id"), req, resp)
}

// save writes rule to state and identity.
func (r *reverseProxyResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, rule dsmappportal.Rule, diags *diag.Diagnostics) {
	endpoint := func(e dsmappportal.Endpoint) types.Object {
		v, d := types.ObjectValue(endpointTypes, map[string]attr.Value{
			"protocol": types.StringValue(protocolName(e.Protocol)),
			"hostname": types.StringPointerValue(e.Host),
			"port":     types.Int64Value(e.Port),
		})
		diags.Append(d...)

		return v
	}

	headers := make([]attr.Value, 0, len(rule.Headers))
	for _, h := range rule.Headers {
		v, d := types.ObjectValue(headerTypes, map[string]attr.Value{"name": types.StringValue(h.Name), "value": types.StringValue(h.Value)})
		diags.Append(d...)
		headers = append(headers, v)
	}

	list, d := types.ListValue(types.ObjectType{AttrTypes: headerTypes}, headers)
	diags.Append(d...)

	m := reverseProxyModel{
		ID:                       types.StringValue(rule.UUID),
		Description:              types.StringValue(rule.Description),
		Source:                   endpoint(rule.Source),
		Destination:              endpoint(rule.Destination),
		HSTS:                     types.BoolValue(rule.HSTS),
		AccessControlProfileID:   types.StringPointerValue(rule.Profile),
		CustomHeaders:            list,
		ConnectTimeout:           types.Int64Value(rule.ConnectTimeout),
		SendTimeout:              types.Int64Value(rule.SendTimeout),
		ReadTimeout:              types.Int64Value(rule.ReadTimeout),
		HTTPVersion:              types.StringValue(httpVersionName(rule.HTTPVersion)),
		UseDestinationErrorPages: types.BoolValue(!rule.InterceptErrors),
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, reverseProxyIdentityModel{ID: types.StringValue(rule.UUID)})...)
	}
}
