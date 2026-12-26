package notification

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmnotification "github.com/emberstack/terraform-provider-synology/internal/dsm/notification"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

const templateKind = "notification rule template"

var (
	_ resource.ResourceWithConfigure      = (*notificationRuleTemplateResource)(nil)
	_ resource.ResourceWithIdentity       = (*notificationRuleTemplateResource)(nil)
	_ resource.ResourceWithImportState    = (*notificationRuleTemplateResource)(nil)
	_ resource.ResourceWithValidateConfig = (*notificationRuleTemplateResource)(nil)
)

// NewNotificationRuleTemplateResource returns the
// synology_notification_rule_template resource.
func NewNotificationRuleTemplateResource() resource.Resource {
	return &notificationRuleTemplateResource{}
}

type notificationRuleTemplateResource struct {
	data *kit.ProviderData
}

type templateModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	EnabledEvents types.Set    `tfsdk:"enabled_events"`
}

func (r *notificationRuleTemplateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_notification_rule_template"
}

func (r *notificationRuleTemplateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A notification rule template (Control Panel > Notification > Rules): the events a notification channel, " +
			"such as a `synology_notification_webhook`, sends. Every event DSM knows and the configuration does not list is off. " +
			"Creating a template whose name DSM already lists is refused: import it instead, by its id. DSM's built-in " +
			"templates All, Warning and Critical (ids 1-3) import like any other. What DSM does when one is changed or deleted " +
			"is untested, and destroying the resource asks DSM to delete the template. Events a template holds that DSM does not list among its " +
			"notification events, such as those of a package removed since, are not managed: they are neither shown nor " +
			"changed. The template is bound to DSM's id and its name: a template under the id with another name, one renamed " +
			"in DSM included, is refused as replaced outside Terraform and never changed or deleted. " +
			"An import binds to whatever DSM holds under the id.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id of the template, a number; channels take it as `rule_template_id`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"name": schema.StringAttribute{Description: "The template's name.", Required: true},
			"enabled_events": schema.SetAttribute{
				Description: "The tags of the events the template sends, such as `AutoBlockAdd`; with none, it sends nothing. " +
					"Each must be an event DSM knows; Control Panel > Notification > Rules lists them. " +
					"An update stops when it finds them changed in DSM since the plan.",
				ElementType: types.StringType, Required: true,
			},
		},
	}
}

func (r *notificationRuleTemplateResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's id of the template.", RequiredForImport: true},
		},
	}
}

func (r *notificationRuleTemplateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *notificationRuleTemplateResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config templateModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if kit.Known(config.Name) && strings.TrimSpace(config.Name.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Empty name", "name must not be empty.")
	}
}

func setTemplateState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmnotification.Template, diags *diag.Diagnostics) {
	events, d := types.SetValueFrom(ctx, types.StringType, t.Enabled)
	diags.Append(d...)

	m := templateModel{ID: types.StringValue(strconv.FormatInt(t.ID, 10)), Name: types.StringValue(t.Name), EnabledEvents: events}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, idIdentityModel{ID: m.ID})...)
	}
}

// resolveEvents reads the events DSM knows and the configured ones, sorted,
// each of which must be one of DSM's. A problem goes to diags.
func (r *notificationRuleTemplateResource) resolveEvents(ctx context.Context, m templateModel, diags *diag.Diagnostics) (dsmEvents, enabled []string) {
	diags.Append(m.EnabledEvents.ElementsAs(ctx, &enabled, false)...)

	if diags.HasError() {
		return nil, nil
	}

	slices.Sort(enabled)

	const summary = "Checking the events of the DSM " + templateKind

	dsmEvents, err := dsmnotification.Events(ctx, r.data.Client)
	if err != nil {
		kit.AddError(diags, summary, err)
		return nil, nil
	}

	var unknown []string

	for _, tag := range enabled {
		if !slices.Contains(dsmEvents, tag) {
			unknown = append(unknown, tag)
		}
	}

	if len(unknown) > 0 {
		kit.AddError(diags, summary, kit.Problemf("DSM knows no event %s; Control Panel > Notification > Rules lists the events", strings.Join(unknown, ", ")))
	}

	return dsmEvents, enabled
}

func templateShows(t dsmnotification.Template, name string, enabled []string) bool {
	return t.Name == name && slices.Equal(t.Enabled, enabled)
}

// managedEvents limits a template's enabled events to dsmEvents, the ones DSM
// lists among its notification events: the only ones the resource manages, as a
// configuration can list no other.
func managedEvents(enabled, dsmEvents []string) []string {
	return slices.DeleteFunc(enabled, func(tag string) bool { return !slices.Contains(dsmEvents, tag) })
}

// getTemplate reads the template with id and its managed events.
func (r *notificationRuleTemplateResource) getTemplate(ctx context.Context, id int64, dsmEvents []string) (dsmnotification.Template, bool, error) {
	t, found, err := dsmnotification.GetTemplate(ctx, r.data.Client, id)
	t.Enabled = managedEvents(t.Enabled, dsmEvents)

	return t, found, err
}

// templateReplaced explains why DSM's template under the id in state is not
// the one Terraform manages, or returns "": its name differs from the one in
// state. A name that is null, as after an import, binds to whatever DSM
// holds.
func templateReplaced(state types.String, t dsmnotification.Template) string {
	if !kit.Known(state) || t.Name == state.ValueString() {
		return ""
	}

	return replacedByName("rule template", t.ID, t.Name, state.ValueString())
}

func (r *notificationRuleTemplateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan templateModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := plan.Name.ValueString()

	dsmEvents, enabled := r.resolveEvents(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	list, err := dsmnotification.ListTemplates(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM rule templates before create", err)
		return
	}

	if i := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.Name == name }); i >= 0 {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "DSM "+templateKind+" already exists",
			fmt.Sprintf("DSM already has a rule template named %q (id %d). Import it with an import block instead of creating it.", name, list[i].ID))

		return
	}

	id, writeErr := dsmnotification.CreateTemplate(ctx, c, name, dsmEvents, enabled)
	if writeErr != nil && !client.OutcomeUnknown(writeErr) {
		kit.AddError(&resp.Diagnostics, "Creating DSM "+templateKind, writeErr)
		return
	}

	var created *dsmnotification.Template

	_, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		if writeErr != nil {
			// The reply, and with it the id, was lost: find the name.
			list, err := dsmnotification.ListTemplates(ctx, c)
			if err != nil {
				return false, err
			}

			i := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.Name == name })
			if i < 0 {
				return false, nil
			}

			id = list[i].ID
		}

		t, found, err := r.getTemplate(ctx, id, dsmEvents)
		if err != nil || !found {
			return false, err
		}

		created = &t

		return true, nil
	})

	switch {
	case created == nil && writeErr != nil:
		kit.AddError(&resp.Diagnostics, "Creating DSM "+templateKind, writeErr)
	case created == nil && readErr != nil:
		kit.CreatedUnread(&resp.Diagnostics, templateKind, name, readErr)
	case created == nil:
		resp.Diagnostics.AddError("DSM accepted the change, but did not show it",
			fmt.Sprintf("DSM acknowledged creating the rule template %q, but does not list it. Nothing was saved to state.", name))
	default:
		setTemplateState(ctx, &resp.State, resp.Identity, *created, &resp.Diagnostics)

		switch {
		case writeErr != nil:
			kit.LostReply(&resp.Diagnostics, templateKind, name, false)
		case !templateShows(*created, name, enabled):
			kit.NotStored(&resp.Diagnostics, templateKind, "events", false)
		}
	}
}

func (r *notificationRuleTemplateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state templateModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id, ok := parseID(state.ID.ValueString())
	if !ok {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid rule template id", "DSM's rule template ids are numbers.")
		return
	}

	dsmEvents, err := dsmnotification.Events(ctx, r.data.Client)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind, err)
		return
	}

	t, found, err := r.getTemplate(ctx, id, dsmEvents)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind, err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if detail := templateReplaced(state.Name, t); detail != "" {
		resp.Diagnostics.AddError("DSM "+templateKind+" was replaced outside Terraform", detail)
		return
	}

	setTemplateState(ctx, &resp.State, resp.Identity, t, &resp.Diagnostics)
}

func (r *notificationRuleTemplateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state templateModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id, _ := parseID(state.ID.ValueString())
	name := plan.Name.ValueString()

	dsmEvents, enabled := r.resolveEvents(ctx, plan, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	list, err := dsmnotification.ListTemplates(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind+" before update", err)
		return
	}

	current := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.ID == id })
	if current < 0 {
		resp.Diagnostics.AddError("DSM "+templateKind+" is gone", fmt.Sprintf("Rule template %d was deleted outside Terraform. Refresh to plan creating it again.", id))
		return
	}

	if detail := templateReplaced(state.Name, list[current]); detail != "" {
		resp.Diagnostics.AddError("DSM "+templateKind+" was replaced outside Terraform", detail)
		return
	}

	if i := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.Name == name && t.ID != id }); i >= 0 {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Name taken", fmt.Sprintf("DSM already has another rule template named %q (id %d).", name, list[i].ID))
		return
	}

	// The events are authoritative: a change made in DSM after the plan
	// would be overwritten unseen, so the apply stops instead.
	now, err := dsmnotification.TemplateEvents(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind+" before update", err)
		return
	}

	var priorEvents []string

	resp.Diagnostics.Append(state.EnabledEvents.ElementsAs(ctx, &priorEvents, false)...)
	slices.Sort(priorEvents)

	if resp.Diagnostics.HasError() {
		return
	}

	if !slices.Equal(managedEvents(now, dsmEvents), priorEvents) {
		resp.Diagnostics.AddError("Rule template events changed after the plan",
			fmt.Sprintf("The events rule template %d sends in DSM differ from the ones the plan was made against, so the apply stops "+
				"instead of overwriting changes nobody reviewed. Run terraform plan again.", id))

		return
	}

	var last *dsmnotification.Template

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM " + templateKind,
		Err:     dsmnotification.SetTemplate(ctx, c, id, name, dsmEvents, enabled),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			t, found, err := r.getTemplate(ctx, id, dsmEvents)
			if err != nil || !found {
				return false, err
			}

			last = &t

			return templateShows(t, name, enabled), nil
		},
		NotStored: "DSM acknowledged the change to the rule template, but did not show it within the time allowed. State keeps what DSM shows.",
	})

	if last != nil {
		setTemplateState(ctx, &resp.State, resp.Identity, *last, &resp.Diagnostics)
	}
}

func (r *notificationRuleTemplateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state templateModel

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id, _ := parseID(state.ID.ValueString())

	list, err := dsmnotification.ListTemplates(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind+" before delete", err)
		return
	}

	current := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.ID == id })
	if current < 0 {
		return
	}

	if detail := templateReplaced(state.Name, list[current]); detail != "" {
		resp.Diagnostics.AddError("DSM "+templateKind+" was replaced outside Terraform", detail)
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM " + templateKind,
		Err:     dsmnotification.DeleteTemplate(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			list, err := dsmnotification.ListTemplates(ctx, c)
			return !slices.ContainsFunc(list, func(t dsmnotification.Template) bool { return t.ID == id }), err
		},
		NotStored: "DSM acknowledged deleting the rule template, but still lists it. A template a channel uses may not be deletable.",
	})
}

func (r *notificationRuleTemplateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importByID(ctx, "a rule template", req, resp)
}
