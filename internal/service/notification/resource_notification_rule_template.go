package notification

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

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
	_ resource.ResourceWithConfigure      = (*templateResource)(nil)
	_ resource.ResourceWithIdentity       = (*templateResource)(nil)
	_ resource.ResourceWithImportState    = (*templateResource)(nil)
	_ resource.ResourceWithValidateConfig = (*templateResource)(nil)
)

// NewNotificationRuleTemplateResource returns the
// synology_notification_rule_template resource.
func NewNotificationRuleTemplateResource() resource.Resource {
	return &templateResource{}
}

type templateResource struct {
	data *kit.ProviderData
}

type templateModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	EnabledEvents types.Set    `tfsdk:"enabled_events"`
}

func (r *templateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_notification_rule_template"
}

func (r *templateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A notification rule template (Control Panel > Notification > Rules): the events a notification channel, " +
			"such as a `synology_notification_webhook`, sends. Every event DSM knows and the configuration does not list is off. " +
			"Creating a template whose name DSM already lists is refused: import it instead, by its id. The built-in templates " +
			"All, Warning and Critical (ids 1-3) cannot be managed. Events a template holds that DSM does not list among its " +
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
				Description: "The tags of the events the template sends, such as `AutoBlockAdd` or `SystemBoot`, at least one. " +
					"Each must be an event DSM knows; Control Panel > Notification > Rules lists them. " +
					"An update stops when it finds them changed in DSM since the plan.",
				ElementType: types.StringType, Required: true,
			},
		},
	}
}

func (r *templateResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"id": identityschema.StringAttribute{Description: "DSM's id of the template.", RequiredForImport: true},
		},
	}
}

func (r *templateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *templateResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config templateModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if !config.EnabledEvents.IsNull() && !config.EnabledEvents.IsUnknown() && len(config.EnabledEvents.Elements()) == 0 {
		resp.Diagnostics.AddAttributeError(path.Root("enabled_events"), "No events", "DSM refuses a template with every event off; list at least one.")
	}

	if !config.Name.IsNull() && !config.Name.IsUnknown() && strings.TrimSpace(config.Name.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("name"), "Empty name", "name must not be empty.")
	}
}

func setTemplateState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, t dsmnotification.Template) error {
	events, diags := types.SetValueFrom(ctx, types.StringType, t.Enabled)
	if diags.HasError() {
		return kit.Problemf("the template's events cannot be stored")
	}

	m := templateModel{ID: types.StringValue(strconv.FormatInt(t.ID, 10)), Name: types.StringValue(t.Name), EnabledEvents: events}

	if diags := state.Set(ctx, m); diags.HasError() {
		return kit.Problemf("the template cannot be stored")
	}

	if identity != nil {
		if diags := identity.Set(ctx, idIdentityModel{ID: m.ID}); diags.HasError() {
			return kit.Problemf("the template's identity cannot be stored")
		}
	}

	return nil
}

// planned reads the configured events and checks each against DSM's events,
// which it returns.
func (r *templateResource) planned(ctx context.Context, m templateModel) (all, enabled []string, err error) {
	if diags := m.EnabledEvents.ElementsAs(ctx, &enabled, false); diags.HasError() {
		return nil, nil, kit.Problemf("enabled_events cannot be read")
	}

	slices.Sort(enabled)

	all, err = dsmnotification.Events(ctx, r.data.Client)
	if err != nil {
		return nil, nil, err
	}

	var unknown []string

	for _, tag := range enabled {
		if !slices.Contains(all, tag) {
			unknown = append(unknown, tag)
		}
	}

	if len(unknown) > 0 {
		return nil, nil, kit.Problemf("DSM knows no event %s; Control Panel > Notification > Rules lists the events", strings.Join(unknown, ", "))
	}

	return all, enabled, nil
}

func templateShows(t dsmnotification.Template, name string, enabled []string) bool {
	return t.Name == name && slices.Equal(t.Enabled, enabled)
}

// getTemplate reads the template with id, its enabled events limited to the
// ones DSM lists among its notification events: the only ones the resource
// manages, as a configuration can list no other.
func (r *templateResource) getTemplate(ctx context.Context, id int64) (dsmnotification.Template, bool, error) {
	t, found, err := dsmnotification.GetTemplate(ctx, r.data.Client, id)
	if err != nil || !found {
		return t, found, err
	}

	all, err := dsmnotification.Events(ctx, r.data.Client)
	if err != nil {
		return t, false, err
	}

	t.Enabled = slices.DeleteFunc(t.Enabled, func(tag string) bool { return !slices.Contains(all, tag) })

	return t, true, nil
}

// templateReplaced explains why DSM's template under the id in state is not
// the one Terraform manages, or returns "": its name differs from the one in
// state. A name that is null, as after an import, binds to whatever DSM
// holds.
func templateReplaced(state types.String, t dsmnotification.Template) string {
	if state.IsNull() || state.IsUnknown() || t.Name == state.ValueString() {
		return ""
	}

	return replacedByName("rule template", t.ID, t.Name, state.ValueString())
}

func (r *templateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan templateModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	name := plan.Name.ValueString()

	all, enabled, err := r.planned(ctx, plan)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Checking the events of the DSM "+templateKind, err)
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

	id, writeErr := dsmnotification.CreateTemplate(ctx, c, name, all, enabled)
	if writeErr != nil && !client.OutcomeUnknown(writeErr) {
		kit.AddError(&resp.Diagnostics, "Creating DSM "+templateKind, writeErr)
		return
	}

	var (
		created *dsmnotification.Template
		readErr error
	)

	_, readErr = kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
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

		t, found, err := r.getTemplate(ctx, id)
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
		if err := setTemplateState(ctx, &resp.State, resp.Identity, *created); err != nil {
			kit.AddError(&resp.Diagnostics, "Saving DSM "+templateKind, err)
			return
		}

		switch {
		case writeErr != nil:
			kit.LostReply(&resp.Diagnostics, templateKind, name, false)
		case !templateShows(*created, name, enabled):
			kit.NotStored(&resp.Diagnostics, templateKind, "events", false)
		}
	}
}

func (r *templateResource) idOf(ctx context.Context, state tfsdk.State) (int64, bool) {
	var id types.String

	state.GetAttribute(ctx, path.Root("id"), &id)

	return parseID(id.ValueString())
}

func (r *templateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	id, ok := r.idOf(ctx, req.State)
	if !ok {
		resp.Diagnostics.AddAttributeError(path.Root("id"), "Invalid rule template id", "DSM's rule template ids are numbers.")
		return
	}

	if id <= dsmnotification.TemplateCritical {
		resp.Diagnostics.AddError("Built-in rule template", fmt.Sprintf("Rule template %d is one of DSM's built-in templates, which the provider does not manage.", id))
		return
	}

	t, found, err := r.getTemplate(ctx, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind, err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	var name types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &name)...)

	if detail := templateReplaced(name, t); detail != "" {
		resp.Diagnostics.AddError("DSM "+templateKind+" was replaced outside Terraform", detail)
		return
	}

	if err := setTemplateState(ctx, &resp.State, resp.Identity, t); err != nil {
		kit.AddError(&resp.Diagnostics, "Saving DSM "+templateKind, err)
	}
}

func (r *templateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state templateModel

	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, req.State.Raw)...)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id, _ := r.idOf(ctx, req.State)
	name := plan.Name.ValueString()

	all, enabled, err := r.planned(ctx, plan)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Checking the events of the DSM "+templateKind, err)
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
	now, found, err := r.getTemplate(ctx, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind+" before update", err)
		return
	}

	if !found {
		resp.Diagnostics.AddError("DSM "+templateKind+" is gone", fmt.Sprintf("Rule template %d was deleted outside Terraform. Refresh to plan creating it again.", id))
		return
	}

	var planned []string

	resp.Diagnostics.Append(state.EnabledEvents.ElementsAs(ctx, &planned, false)...)
	slices.Sort(planned)

	if resp.Diagnostics.HasError() {
		return
	}

	if !slices.Equal(now.Enabled, planned) {
		resp.Diagnostics.AddError("Rule template events changed after the plan",
			fmt.Sprintf("The events rule template %d sends in DSM differ from the ones the plan was made against, so the apply stops "+
				"instead of overwriting changes nobody reviewed. Run terraform plan again.", id))

		return
	}

	var last *dsmnotification.Template

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM " + templateKind,
		Err:     dsmnotification.SetTemplate(ctx, c, id, name, all, enabled),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			t, found, err := r.getTemplate(ctx, id)
			if err != nil || !found {
				return false, err
			}

			last = &t

			return templateShows(t, name, enabled), nil
		},
		NotStored: "DSM acknowledged the change to the rule template, but did not show it within the time allowed. State keeps what DSM shows.",
	})

	if last != nil {
		if err := setTemplateState(ctx, &resp.State, resp.Identity, *last); err != nil {
			kit.AddError(&resp.Diagnostics, "Saving DSM "+templateKind, err)
		}
	}
}

func (r *templateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	c := r.data.Client
	id, _ := r.idOf(ctx, req.State)

	list, err := dsmnotification.ListTemplates(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM "+templateKind+" before delete", err)
		return
	}

	current := slices.IndexFunc(list, func(t dsmnotification.Template) bool { return t.ID == id })
	if current < 0 {
		return
	}

	var name types.String

	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("name"), &name)...)

	if detail := templateReplaced(name, list[current]); detail != "" {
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

func (r *templateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importByID(ctx, "a rule template", req, resp)
}
