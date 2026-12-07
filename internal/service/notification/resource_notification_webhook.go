package notification

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64default"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const webhookKind = "notification webhook"

var (
	webhookTypes   = []string{"custom", "chat", "teams"}
	webhookMethods = []string{"post", "get"}
	contentTypes   = []string{"application/json", "application/x-www-form-urlencoded", "multipart/form-data", "text/xml"}
)

var (
	_ resource.ResourceWithConfigure      = (*webhookResource)(nil)
	_ resource.ResourceWithIdentity       = (*webhookResource)(nil)
	_ resource.ResourceWithImportState    = (*webhookResource)(nil)
	_ resource.ResourceWithValidateConfig = (*webhookResource)(nil)
)

// NewNotificationWebhookResource returns the synology_notification_webhook
// resource.
func NewNotificationWebhookResource() resource.Resource {
	return &webhookResource{}
}

type webhookResource struct {
	data *kit.ProviderData
}

type webhookModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Type           types.String `tfsdk:"type"`
	URL            types.String `tfsdk:"url_wo"`
	URLVersion     types.Int64  `tfsdk:"url_wo_version"`
	Headers        types.Map    `tfsdk:"headers_wo"`
	Method         types.String `tfsdk:"method"`
	ContentType    types.String `tfsdk:"content_type"`
	Body           types.String `tfsdk:"body"`
	RuleTemplateID types.Int64  `tfsdk:"rule_template_id"`
	Interval       types.Int64  `tfsdk:"interval_minutes"`
	Prefix         types.String `tfsdk:"prefix"`
	DefaultLang    types.Bool   `tfsdk:"use_default_language"`
}

type idIdentityModel struct {
	ID types.String `tfsdk:"id"`
}

func (r *webhookResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_notification_webhook"
}

func quoted(items []string) string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		out = append(out, "`"+s+"`")
	}

	return strings.Join(out, ", ")
}

func (r *webhookResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A webhook DSM sends notifications to (Control Panel > Notification > Webhooks): a URL it calls with each message. " +
			"The URL and headers often carry a token, so they are write-only; DSM's copy is never read into state, and a change made in DSM " +
			"is not detected. SMS and LINE webhooks are not managed. The provider never sends a test message. " +
			"Creating a webhook whose name DSM already lists is refused: import it instead, by its id. The webhook is bound to " +
			"DSM's id and its name: a webhook under the id with another name, one renamed in DSM included, is refused as replaced " +
			"outside Terraform and never changed or deleted. An import binds to whatever DSM holds under the id. " +
			"A write DSM answers with an error is an error, even when the readable settings read back as configured; " +
			"state keeps the prior `url_wo_version` and `body`, so the next apply sends the URL, headers and body again.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id of the webhook, a number.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Description: "The webhook's name, as DSM lists it.", Required: true},
			"type": schema.StringAttribute{
				Description: "The kind of service: `custom`, `chat` (Google Chat) or `teams` (Microsoft Teams). Defaults to `custom`. Changing it replaces the webhook.",
				Optional:    true, Computed: true, Default: stringdefault.StaticString("custom"),
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"url_wo": schema.StringAttribute{
				Description: "The URL DSM calls, `http` or `https`. Write-only: sent with every write, never stored. " +
					"Change `url_wo_version` to send a new one.",
				Required: true, WriteOnly: true, Sensitive: true,
			},
			"url_wo_version": schema.Int64Attribute{
				Description: "Any number; change it to send `url_wo` and `headers_wo` again when only they changed.",
				Optional:    true,
			},
			"headers_wo": schema.MapAttribute{
				Description: "Extra request headers, by name. Write-only: sent with every write, never stored.",
				ElementType: types.StringType, Optional: true, WriteOnly: true, Sensitive: true,
			},
			"method": schema.StringAttribute{
				Description: "The HTTP method: `post` (the default) or `get`.",
				Optional:    true, Computed: true, Default: stringdefault.StaticString("post"),
			},
			"content_type": schema.StringAttribute{
				Description: "The body's content type for `post`: " + quoted(contentTypes) + ". Defaults to `application/json`. " +
					"For a `get`, it is not read back from DSM's headers.",
				Optional: true, Computed: true, Default: stringdefault.StaticString("application/json"),
			},
			"body": schema.StringAttribute{
				Description: "The request body for `post`. DSM replaces `@@TEXT@@` with the message. Defaults to empty. " +
					"DSM's copy may carry a token, so it is not read into state: after an import, state holds an empty body until an " +
					"apply sends the configured one. When an update DSM acknowledged reads back another body than the one sent, the " +
					"apply fails, state takes the body DSM shows (the only time it is read into state), and the next plan sends the " +
					"configured body again.",
				Optional: true, Computed: true, Default: stringdefault.StaticString(""),
			},
			"rule_template_id": schema.Int64Attribute{
				Description: "The rule template that picks the events sent: 1 All, 2 Warning, 3 Critical, or the `id` of a `synology_notification_rule_template`. Defaults to 1.",
				Optional:    true, Computed: true, Default: int64default.StaticInt64(dsmnotification.TemplateAll),
			},
			"interval_minutes": schema.Int64Attribute{
				Description: "The least time between two messages, in minutes; 0 (the default) sends each at once.",
				Optional:    true, Computed: true, Default: int64default.StaticInt64(0),
			},
			"prefix": schema.StringAttribute{
				Description: "Text DSM puts before each message. Defaults to empty.",
				Optional:    true, Computed: true, Default: stringdefault.StaticString(""),
			},
			"use_default_language": schema.BoolAttribute{
				Description: "Whether messages use the language of DSM's notifications rather than the browser's. Defaults to false.",
				Optional:    true, Computed: true, Default: booldefault.StaticBool(false),
			},
		},
	}
}

func (r *webhookResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's id of the webhook.", RequiredForImport: true},
		},
	}
}

func (r *webhookResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func oneOf(diags *diag.Diagnostics, v types.String, name string, allowed []string) {
	if !v.IsNull() && !v.IsUnknown() && !slices.Contains(allowed, v.ValueString()) {
		diags.AddAttributeError(path.Root(name), "Invalid "+name, name+" must be one of "+quoted(allowed)+".")
	}
}

func (r *webhookResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config webhookModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	oneOf(&resp.Diagnostics, config.Type, "type", webhookTypes)
	oneOf(&resp.Diagnostics, config.Method, "method", webhookMethods)
	oneOf(&resp.Diagnostics, config.ContentType, "content_type", contentTypes)

	if !config.URL.IsNull() && !config.URL.IsUnknown() {
		// The URL is a secret: the message never quotes it.
		if u, err := url.Parse(config.URL.ValueString()); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			resp.Diagnostics.AddAttributeError(path.Root("url_wo"), "Invalid URL", "url_wo must be an http or https URL.")
		}
	}

	if n := config.Interval; !n.IsNull() && !n.IsUnknown() && n.ValueInt64() < 0 {
		resp.Diagnostics.AddAttributeError(path.Root("interval_minutes"), "Invalid interval", "interval_minutes must not be negative.")
	}

	// A post carries content_type as its Content-Type header already.
	post := config.Method.IsNull() || (!config.Method.IsUnknown() && config.Method.ValueString() == "post")

	for name, v := range config.Headers.Elements() {
		s, ok := v.(types.String)
		if strings.ContainsAny(name, ":\r\n") || name == "" || (ok && strings.ContainsAny(s.ValueString(), "\r\n")) {
			resp.Diagnostics.AddAttributeError(path.Root("headers_wo"), "Invalid header",
				"A header name must not be empty or hold a colon or a line break, and a value must not hold a line break.")
		}

		if post && strings.EqualFold(strings.TrimSpace(name), "Content-Type") {
			resp.Diagnostics.AddAttributeError(path.Root("headers_wo"), "Content-Type header",
				"A post sends content_type as its Content-Type header: set content_type instead of a Content-Type header.")
		}
	}
}

// spec builds what DSM stores from the plan and the configuration's
// write-only values.
func spec(ctx context.Context, plan, config webhookModel, diags *diag.Diagnostics) dsmnotification.WebhookSpec {
	headers := map[string]string{}
	if !config.Headers.IsNull() {
		diags.Append(config.Headers.ElementsAs(ctx, &headers, false)...)
	}

	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}

	sort.Strings(names)

	lines := make([]string, 0, len(names))
	for _, name := range names {
		lines = append(lines, name+":"+headers[name])
	}

	raw := config.URL.ValueString()

	return dsmnotification.WebhookSpec{
		Name: plan.Name.ValueString(), Type: plan.Type.ValueString(), URL: client.NewSecret(raw),
		Method: plan.Method.ValueString(), ContentType: plan.ContentType.ValueString(), Headers: lines, Body: plan.Body.ValueString(),
		TemplateID: plan.RuleTemplateID.ValueInt64(), Interval: plan.Interval.ValueInt64(), Prefix: plan.Prefix.ValueString(),
		DefaultLang: plan.DefaultLang.ValueBool(), SSL: dsmnotification.HTTPS(raw),
	}
}

// webhookShows reports whether DSM's webhook reads as s.
func webhookShows(h dsmnotification.Webhook, s dsmnotification.WebhookSpec) bool {
	eqS := func(p *string, v string) bool { return p != nil && *p == v }
	eqI := func(p *int64, v int64) bool { return p != nil && *p == v }

	return h.Name == s.Name && eqS(h.Type, s.Type) && eqS(h.Method, s.Method) && eqI(h.TemplateID, s.TemplateID) &&
		eqI(h.Interval, s.Interval) && eqS(h.Prefix, s.Prefix) && h.DefaultLang != nil && *h.DefaultLang == s.DefaultLang &&
		(s.Method != "post" || eqS(h.ContentType, s.ContentType)) && eqS(h.Body, s.SentBody())
}

// webhookReplaced explains why DSM's webhook under the id in state is not the
// one Terraform manages, or returns "": its name differs from the one in
// state. DSM has been seen to give a new webhook a new id, but the provider
// cannot tell a webhook renamed in DSM from another one, so it neither
// changes nor deletes it. A name that is null, as after an import, binds to
// whatever DSM holds.
func webhookReplaced(state webhookModel, h dsmnotification.Webhook) string {
	if state.Name.IsNull() || state.Name.IsUnknown() || h.Name == state.Name.ValueString() {
		return ""
	}

	return replacedByName("webhook", h.ID, h.Name, state.Name.ValueString())
}

// replacedByName explains a notification object whose name in DSM differs
// from the one in state.
func replacedByName(what string, id int64, inDSM, inState string) string {
	return fmt.Sprintf("DSM's %s with id %d is named %q, but state has %q. The provider cannot tell a %s renamed in DSM from "+
		"another one, so it will not change or delete it. Rename it back in DSM if it is the one Terraform manages; otherwise "+
		"forget it with a removed block (lifecycle { destroy = false }) and import or create the %s again.", what, id, inDSM, inState, what, what)
}

// setWebhookState writes what DSM shows to state; the write-only values and
// the body, which may carry a token and is not read into state, come from
// prior. Only an update whose read-back shows another body than the one sent
// puts DSM's body into prior, so the drift shows. DSM's content type is read
// back only for a post, as DSM's form reads it: a get sends no body.
func setWebhookState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, h dsmnotification.Webhook, prior webhookModel, diags *diag.Diagnostics) {
	m := webhookModel{
		ID:             types.StringValue(strconv.FormatInt(h.ID, 10)),
		Name:           types.StringValue(h.Name),
		Type:           types.StringPointerValue(h.Type),
		URL:            types.StringNull(),
		URLVersion:     prior.URLVersion,
		Headers:        types.MapNull(types.StringType),
		Method:         types.StringPointerValue(h.Method),
		ContentType:    prior.ContentType,
		Body:           prior.Body,
		RuleTemplateID: types.Int64PointerValue(h.TemplateID),
		Interval:       types.Int64PointerValue(h.Interval),
		Prefix:         types.StringPointerValue(h.Prefix),
		DefaultLang:    types.BoolPointerValue(h.DefaultLang),
	}

	if h.ContentType != nil && h.Method != nil && *h.Method == "post" {
		m.ContentType = types.StringValue(*h.ContentType)
	}

	if m.ContentType.IsNull() || m.ContentType.IsUnknown() {
		m.ContentType = types.StringValue("application/json")
	}

	if m.Body.IsNull() || m.Body.IsUnknown() {
		m.Body = types.StringValue("")
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, idIdentityModel{ID: m.ID})...)
	}
}

func findWebhookNamed(hooks []dsmnotification.Webhook, name string) (dsmnotification.Webhook, bool) {
	i := slices.IndexFunc(hooks, func(h dsmnotification.Webhook) bool { return h.Name == name })
	if i < 0 {
		return dsmnotification.Webhook{}, false
	}

	return hooks[i], true
}

func (r *webhookResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config webhookModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	s := spec(ctx, plan, config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	hooks, err := dsmnotification.ListWebhooks(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM webhooks before create", err)
		return
	}

	if h, found := findWebhookNamed(hooks, s.Name); found {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "DSM "+webhookKind+" already exists",
			fmt.Sprintf("DSM already has a webhook named %q (id %d). Import it with an import block instead of creating it.", s.Name, h.ID))

		return
	}

	writeErr := dsmnotification.CreateWebhook(ctx, c, s)
	if writeErr != nil && !client.OutcomeUnknown(writeErr) {
		kit.AddError(&resp.Diagnostics, "Creating DSM "+webhookKind, writeErr)
		return
	}

	var created *dsmnotification.Webhook

	budget := r.data.Budget(readBackBudget)

	_, readErr := kit.Converge(ctx, budget, func(ctx context.Context) (bool, error) {
		hooks, err := dsmnotification.ListWebhooks(ctx, c)
		if err != nil {
			return false, err
		}

		if h, found := findWebhookNamed(hooks, s.Name); found {
			created = &h
			return true, nil
		}

		return false, nil
	})

	switch {
	case created == nil && writeErr != nil:
		kit.AddError(&resp.Diagnostics, "Creating DSM "+webhookKind, writeErr)
	case created == nil && readErr != nil:
		kit.CreatedUnread(&resp.Diagnostics, webhookKind, s.Name, readErr)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it",
			fmt.Sprintf("DSM acknowledged creating the webhook %q, but does not list it. Nothing was saved to state.", s.Name))
	default:
		setWebhookState(ctx, &resp.State, resp.Identity, *created, plan, &resp.Diagnostics)

		switch {
		case writeErr != nil:
			kit.LostReply(&resp.Diagnostics, webhookKind, s.Name, false)
		case !webhookShows(*created, s):
			kit.NotStored(&resp.Diagnostics, webhookKind, "configuration", false)
		}
	}
}

func parseID(id string) (int64, bool) {
	n, err := strconv.ParseInt(id, 10, 64)
	return n, err == nil && n >= 0
}

func (r *webhookResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state webhookModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, ok := parseID(state.ID.ValueString())
	if !ok {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid webhook id", fmt.Sprintf("%q is not a webhook id; DSM's ids are numbers.", state.ID.ValueString()))
		return
	}

	h, found, err := dsmnotification.FindWebhook(ctx, r.data.Client, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+webhookKind, err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if detail := webhookReplaced(state, h); detail != "" {
		resp.Diagnostics.AddError("DSM "+webhookKind+" was replaced outside Terraform", detail)
		return
	}

	setWebhookState(ctx, &resp.State, resp.Identity, h, state, &resp.Diagnostics)
}

func (r *webhookResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, config, state webhookModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	s := spec(ctx, plan, config, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id, _ := parseID(state.ID.ValueString())

	hooks, err := dsmnotification.ListWebhooks(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+webhookKind+" before update", err)
		return
	}

	i := slices.IndexFunc(hooks, func(h dsmnotification.Webhook) bool { return h.ID == id })
	if i < 0 {
		resp.Diagnostics.AddError("DSM "+webhookKind+" is gone",
			fmt.Sprintf("Webhook %d was deleted outside Terraform. Refresh to plan creating it again.", id))

		return
	}

	if detail := webhookReplaced(state, hooks[i]); detail != "" {
		resp.Diagnostics.AddError("DSM "+webhookKind+" was replaced outside Terraform", detail)
		return
	}

	if h, found := findWebhookNamed(hooks, s.Name); found && h.ID != id {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Name taken",
			fmt.Sprintf("DSM already has another webhook named %q (id %d).", s.Name, h.ID))

		return
	}

	// DSM's list cannot show the URL or the headers, which are write-only.
	// A write DSM answered with an error may or may not have changed them,
	// so it is an error even when the rest reads back as configured: state
	// keeps the prior url_wo_version and body, and the next apply sends them
	// again.
	if writeErr := dsmnotification.SetWebhook(ctx, c, id, s); writeErr != nil {
		kit.AddError(&resp.Diagnostics, "Updating DSM "+webhookKind, writeErr)

		if h, found, err := dsmnotification.FindWebhook(ctx, c, id); err == nil && found {
			setWebhookState(ctx, &resp.State, resp.Identity, h, state, &resp.Diagnostics)
		}

		return
	}

	var last *dsmnotification.Webhook

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM " + webhookKind,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			h, found, err := dsmnotification.FindWebhook(ctx, c, id)
			if err != nil || !found {
				return false, err
			}

			last = &h

			return webhookShows(h, s), nil
		},
		NotStored: "DSM acknowledged the change to the webhook, but did not show it within the time allowed. State keeps what DSM shows.",
	})

	if last != nil {
		// Read keeps the body in state, so a body DSM did not keep would
		// never show as drift: state takes the one DSM shows, and the next
		// plan sends the configured one again. The URL write returned no
		// error, so its version is kept.
		prior := plan
		if last.Body == nil || *last.Body != s.SentBody() {
			prior.Body = types.StringPointerValue(last.Body)

			resp.Diagnostics.AddAttributeError(path.Root("body"), "DSM did not keep the webhook body",
				"DSM shows a different body from the one sent. State holds the body DSM shows, so the next plan shows the change "+
					"and the next apply sends the configured body again.")
		}

		setWebhookState(ctx, &resp.State, resp.Identity, *last, prior, &resp.Diagnostics)
	}
}

func (r *webhookResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state webhookModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id, _ := parseID(state.ID.ValueString())

	h, found, err := dsmnotification.FindWebhook(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+webhookKind+" before delete", err)
		return
	}

	if !found {
		return
	}

	if detail := webhookReplaced(state, h); detail != "" {
		resp.Diagnostics.AddError("DSM "+webhookKind+" was replaced outside Terraform", detail)
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM " + webhookKind,
		Err:     dsmnotification.DeleteWebhook(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmnotification.FindWebhook(ctx, c, id)
			return !found, err
		},
		NotStored: "DSM acknowledged deleting the webhook, but still lists it.",
	})
}

func (r *webhookResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importByID(ctx, "a webhook", req, resp)
}

// importByID imports a resource whose identity and import ID are DSM's
// numeric id.
func importByID(ctx context.Context, what string, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID

	if id == "" && req.Identity != nil {
		var identity idIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		id = identity.ID.ValueString()
	}

	if _, ok := parseID(id); !ok {
		resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import %s by its id, a number; got %q.", what, id))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(id))...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, idIdentityModel{ID: types.StringValue(id)})...)
	}
}
