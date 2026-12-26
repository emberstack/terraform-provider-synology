package filestation

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*fileStationSharingLinkResource)(nil)
	_ resource.ResourceWithImportState    = (*fileStationSharingLinkResource)(nil)
	_ resource.ResourceWithIdentity       = (*fileStationSharingLinkResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*fileStationSharingLinkResource)(nil)
	_ resource.ResourceWithValidateConfig = (*fileStationSharingLinkResource)(nil)
)

// linkTimeLayout is how DSM writes a link's dates, in its local time.
const linkTimeLayout = "2006-01-02 15:04:05"

// maxAccessLimit is the largest access limit DSM's dialog takes.
const maxAccessLimit = 9999

// NewFileStationSharingLinkResource returns the
// synology_filestation_sharing_link resource.
func NewFileStationSharingLinkResource() resource.Resource {
	return &fileStationSharingLinkResource{}
}

type fileStationSharingLinkResource struct {
	data *kit.ProviderData
}

type fileStationSharingLinkResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Path              types.String `tfsdk:"path"`
	PasswordWO        types.String `tfsdk:"password_wo"`
	PasswordWOVersion types.Int64  `tfsdk:"password_wo_version"`
	AllowedUsers      types.Set    `tfsdk:"allowed_users"`
	AllowedGroups     types.Set    `tfsdk:"allowed_groups"`
	Public            types.Bool   `tfsdk:"public"`
	AvailableFrom     types.String `tfsdk:"available_from"`
	ExpiresAt         types.String `tfsdk:"expires_at"`
	AccessLimit       types.Int64  `tfsdk:"access_limit"`
	URL               types.String `tfsdk:"url"`
	Status            types.String `tfsdk:"status"`
	IsFolder          types.Bool   `tfsdk:"is_folder"`
}

func (r *fileStationSharingLinkResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_filestation_sharing_link"
}

func (r *fileStationSharingLinkResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A File Station sharing link to a file or folder. A password or DSM accounts protect it; a link with neither is " +
			"public. DSM makes the link's URL from a random id, and anyone who has the URL can open a public link: the id is a " +
			"bearer secret. So `id` and `url` are sensitive, and the resource is identified and imported by `path`: the id never " +
			"appears in an identity, an import block or a diagnostic. Terraform still keeps `id` and `url` in state, which must be " +
			"protected like any secret store. One managed link per path: creating refuses a path that already has a File Station link (import it instead). Any change but the " +
			"path is made in place; a new path makes a new link, with a new URL, and so does account protection that leaves out every " +
			"user or every group DSM's link lists, since DSM keeps an account list an edit sends empty. Deleting removes the link; " +
			"the file or folder stays. A link whose file or folder is renamed or moved outside Terraform keeps its path and reads as `broken`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "DSM's id of the link, the last segment of its URL. Sensitive: it opens an unprotected link.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"path": schema.StringAttribute{
				Description:   "Path of the file or folder to share, starting with its shared folder; a shared folder itself is allowed. Changing it makes a new link.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"password_wo": schema.StringAttribute{
				Description: "Password to open the link, write-only: Terraform never stores it in plan or state, and DSM never shows " +
					"it again. Sent on create, whenever `password_wo_version` changes, and when the link becomes password-protected. " +
					"Not to be combined with `allowed_users`, `allowed_groups` or `public = true`.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Required with `password_wo`.",
				Optional:    true,
			},
			"allowed_users": schema.SetAttribute{
				Description: "DSM users who may open the link after signing in. With `allowed_groups`, protects the link by account. " +
					"With neither list and no `password_wo`, the link is public.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"allowed_groups": schema.SetAttribute{
				Description: "DSM groups whose members may open the link after signing in. See `allowed_users`.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"public": schema.BoolAttribute{
				Description: "Whether the link has no protection, so that anyone with the URL opens it. Left out, it is true when neither " +
					"`password_wo` nor `allowed_users` or `allowed_groups` is set, and false otherwise. When set, it has to agree " +
					"with them: true without any of them, false with one.",
				Optional: true,
				Computed: true,
			},
			"available_from": schema.StringAttribute{
				Description: "When the link starts working, as `YYYY-MM-DD HH:MM:SS` in DSM's time zone. Unset, it works at once.",
				Optional:    true,
			},
			"expires_at": schema.StringAttribute{
				Description: "When the link stops working, as `YYYY-MM-DD HH:MM:SS` in DSM's time zone. Unset, it never expires.",
				Optional:    true,
			},
			"access_limit": schema.Int64Attribute{
				Description: fmt.Sprintf("How many times the link may be opened, 1 to %d. Unset, without limit.", maxAccessLimit),
				Optional:    true,
			},
			"url": schema.StringAttribute{
				Description:   "The link's URL, as DSM makes it. Sensitive: it opens the link, subject to its protection.",
				Computed:      true,
				Sensitive:     true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"status": schema.StringAttribute{
				Description: "DSM's status of the link: `valid`, `inactive` (before `available_from`), `expired` or `broken` (its path is gone).",
				Computed:    true,
			},
			"is_folder": schema.BoolAttribute{
				Description:   "Whether the link shares a folder.",
				Computed:      true,
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *fileStationSharingLinkResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{
				Description:       "Path of the shared file or folder.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *fileStationSharingLinkResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *fileStationSharingLinkResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if kit.Known(config.Path) {
		if why := client.CheckNASPath(config.Path.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	// A value that is not known yet can still turn out null: it conflicts with
	// nothing, and may be the protection that is set. Terraform validates again
	// at apply, when every value is known.
	undecided := config.PasswordWO.IsUnknown() || config.AllowedUsers.IsUnknown() || config.AllowedGroups.IsUnknown()

	switch n := countTrue(kit.Known(config.PasswordWO), kit.Known(config.AllowedUsers) || kit.Known(config.AllowedGroups), config.Public.ValueBool()); {
	case n > 1:
		resp.Diagnostics.AddError("Conflicting protection", "Set at most one of password_wo, allowed_users and allowed_groups, or public = true.")
	case n == 0 && !undecided && kit.Known(config.Public):
		// DSM has no such link: it would read back as public.
		resp.Diagnostics.AddAttributeError(path.Root("public"), "Conflicting protection",
			"public = false needs password_wo, allowed_users or allowed_groups: a link without any of them is public. Set one, or leave public out.")
	}

	// Without a password DSM answers success, and makes no link on a create and
	// keeps the link as it was on an edit.
	kit.CheckSecretVersion("password_wo", config.PasswordWO, config.PasswordWOVersion, &resp.Diagnostics)

	for name, set := range map[string]types.Set{"allowed_users": config.AllowedUsers, "allowed_groups": config.AllowedGroups} {
		if kit.Known(set) && len(set.Elements()) == 0 {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Empty list", name+" must name at least one account, or be left out.")
		}
	}

	for name, v := range map[string]types.String{"available_from": config.AvailableFrom, "expires_at": config.ExpiresAt} {
		if !kit.Known(v) {
			continue
		}

		// time.Parse also takes a one-digit hour and fractional seconds, which
		// DSM's list never shows back.
		if t, err := time.Parse(linkTimeLayout, v.ValueString()); err != nil || t.Format(linkTimeLayout) != v.ValueString() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid date", name+" must be YYYY-MM-DD HH:MM:SS, such as 2030-12-31 23:59:59.")
		}
	}

	// DSM turns a larger limit into 0, which is no limit at all.
	if v := config.AccessLimit; kit.Known(v) && (v.ValueInt64() < 1 || v.ValueInt64() > maxAccessLimit) {
		resp.Diagnostics.AddAttributeError(path.Root("access_limit"), "Invalid access limit", fmt.Sprintf("access_limit must be 1 to %d; leave it out for no limit.", maxAccessLimit))
	}
}

// impliedPublic is what public is when the configuration leaves it out: true
// for a link without a protection, by the same attributes settings goes by,
// and unknown while one of them can still turn out set. It goes by
// password_wo_version because password_wo can be unknown in every plan, as one
// from an ephemeral resource is.
func impliedPublic(config fileStationSharingLinkResourceModel) types.Bool {
	switch {
	case kit.Known(config.PasswordWOVersion), kit.Known(config.AllowedUsers), kit.Known(config.AllowedGroups):
		return types.BoolValue(false)
	case config.PasswordWOVersion.IsUnknown(), config.AllowedUsers.IsUnknown(), config.AllowedGroups.IsUnknown():
		return types.BoolUnknown()
	}

	return types.BoolValue(true)
}

func countTrue(bs ...bool) int {
	n := 0

	for _, b := range bs {
		if b {
			n++
		}
	}

	return n
}

func (r *fileStationSharingLinkResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, config, state fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)

	if resp.Diagnostics.HasError() {
		return
	}

	if config.Public.IsNull() {
		plan.Public = impliedPublic(config)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("public"), plan.Public)...)
	}

	if req.State.Raw.IsNull() {
		return
	}

	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)

	if resp.Diagnostics.HasError() {
		return
	}

	// The status follows the dates; it is known after an update.
	if !linkSettingsEqual(plan, state) {
		plan.Status = types.StringUnknown()
		resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
	} else {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), state.Status)...)
	}

	r.replaceForEmptyList(ctx, plan, state, resp)
}

// replaceForEmptyList plans a new link when the planned account protection
// leaves out every user or every group DSM's link lists: DSM ignores an empty
// account list in an edit, so it would keep them. Since an edit cannot empty
// a list, a link that had another protection in between may still list
// accounts state does not show: DSM's link is read, not state.
func (r *fileStationSharingLinkResource) replaceForEmptyList(ctx context.Context, plan, state fileStationSharingLinkResourceModel, resp *resource.ModifyPlanResponse) {
	if r.data == nil || plan.AllowedUsers.IsUnknown() || plan.AllowedGroups.IsUnknown() || plan.PasswordWOVersion.IsUnknown() ||
		!plan.PasswordWOVersion.IsNull() || (plan.AllowedUsers.IsNull() && plan.AllowedGroups.IsNull()) || !kit.Known(state.ID) {
		return
	}

	l, found, err := dsmfilestation.FindLink(ctx, r.data.Client, state.ID.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing link", err)
		return
	}

	if !found {
		return
	}

	if (plan.AllowedUsers.IsNull() && len(l.Users) > 0) || (plan.AllowedGroups.IsNull() && len(l.Groups) > 0) {
		// Terraform replaces for a listed path whose value changes; one of
		// the protection's attributes always does here.
		for _, name := range []string{"allowed_users", "allowed_groups", "public", "password_wo_version"} {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root(name))
		}
	}
}

func linkSettingsEqual(a, b fileStationSharingLinkResourceModel) bool {
	return a.PasswordWOVersion.Equal(b.PasswordWOVersion) && a.AllowedUsers.Equal(b.AllowedUsers) && a.AllowedGroups.Equal(b.AllowedGroups) &&
		a.Public.Equal(b.Public) && a.AvailableFrom.Equal(b.AvailableFrom) && a.ExpiresAt.Equal(b.ExpiresAt) && a.AccessLimit.Equal(b.AccessLimit)
}

// settings returns what DSM is to hold for m.
func (r *fileStationSharingLinkResource) settings(ctx context.Context, m fileStationSharingLinkResourceModel, diags *diag.Diagnostics) dsmfilestation.LinkSettings {
	s := dsmfilestation.LinkSettings{
		Protect:       dsmfilestation.ProtectNone,
		DateAvailable: m.AvailableFrom.ValueString(),
		DateExpired:   m.ExpiresAt.ValueString(),
		ExpireTimes:   m.AccessLimit.ValueInt64(),
	}

	switch {
	case !m.PasswordWOVersion.IsNull():
		s.Protect = dsmfilestation.ProtectPassword
	case !m.AllowedUsers.IsNull() || !m.AllowedGroups.IsNull():
		s.Protect = dsmfilestation.ProtectUser
		diags.Append(m.AllowedUsers.ElementsAs(ctx, &s.Users, false)...)
		diags.Append(m.AllowedGroups.ElementsAs(ctx, &s.Groups, false)...)
		slices.Sort(s.Users)
		slices.Sort(s.Groups)
	}

	return s
}

// linkHolds reports whether DSM's link l holds settings s.
func linkHolds(l dsmfilestation.Link, s dsmfilestation.LinkSettings) bool {
	users, groups := slices.Clone(l.Users), slices.Clone(l.Groups)
	slices.Sort(users)
	slices.Sort(groups)

	ok := dsm.Deref(l.Protect) == s.Protect && dsm.Deref(l.DateAvailable) == s.DateAvailable && dsm.Deref(l.DateExpired) == s.DateExpired &&
		l.ExpireTimes != nil && *l.ExpireTimes == s.ExpireTimes

	switch s.Protect {
	case dsmfilestation.ProtectPassword:
		return ok && l.HasPassword != nil && *l.HasPassword
	case dsmfilestation.ProtectUser:
		return ok && slices.Equal(users, s.Users) && slices.Equal(groups, s.Groups)
	}

	return ok
}

// linkPassword returns password_wo from the configuration, or the zero Secret.
func linkPassword(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) client.Secret {
	return client.NewSecret(writeOnlyValue(ctx, config, "password_wo", diags).ValueString())
}

// pathLinks returns DSM's File Station links on p.
func pathLinks(links []dsmfilestation.Link, p string) []dsmfilestation.Link {
	var out []dsmfilestation.Link

	for _, l := range links {
		if l.Path == p && (l.Project == nil || *l.Project == dsmfilestation.ProjectFileStation) {
			out = append(out, l)
		}
	}

	return out
}

func (r *fileStationSharingLinkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	settings := r.settings(ctx, plan, &resp.Diagnostics)
	secret := linkPassword(ctx, req.Config, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	p := plan.Path.ValueString()

	if _, found, err := dsmfilestation.Stat(ctx, c, p); err != nil || !found {
		if err != nil {
			kit.AddError(&resp.Diagnostics, "Reading DSM before creating the link", err)
		} else {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Path is missing", fmt.Sprintf("DSM has nothing at %q to share.", p))
		}

		return
	}

	// Two resources on one path in one apply would each find no link and
	// create one: the check and the create run one path at a time.
	defer dsm.Serialize(c, dsmfilestation.SharingScope+":"+p)()

	before, err := dsmfilestation.ListLinks(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing links", err)
		return
	}

	if len(pathLinks(before, p)) > 0 {
		resp.Diagnostics.AddAttributeError(path.Root("path"), "Path is already shared",
			fmt.Sprintf("DSM already has a sharing link to %q. The provider manages one link per path and never adopts one; import it "+
				"with an import block by path, or delete it in DSM.", p))

		return
	}

	created, writeErr := dsmfilestation.CreateLink(ctx, c, p, settings, secret)

	if writeErr != nil {
		if !client.OutcomeUnknown(writeErr) {
			kit.AddError(&resp.Diagnostics, "Creating DSM sharing link", writeErr)
			return
		}

		// The outcome is unknown: one new link on the path is the one.
		after, err := dsmfilestation.ListLinks(ctx, c)
		if err != nil || len(pathLinks(after, p)) != 1 {
			kit.AddError(&resp.Diagnostics, "Creating DSM sharing link", writeErr)
			resp.Diagnostics.AddError("A sharing link may exist", fmt.Sprintf("DSM's answer was lost; check File Station > Shared Links for a link to %q.", p))

			return
		}

		created = pathLinks(after, p)[0]
	}

	var shown dsmfilestation.Link

	done, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		l, found, err := dsmfilestation.FindLink(ctx, c, created.ID)
		shown = l

		return found && linkHolds(l, settings), err
	})

	// DSM made the link: a read-back that failed or does not show it leaves the
	// link DSM answered the create with, so that state holds its id and the
	// next apply can delete it.
	listed := readErr == nil && shown.ID != ""
	if !listed {
		shown = created
	}

	r.setState(ctx, &resp.State, resp.Identity, plan, shown, &resp.Diagnostics)

	if readErr != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing link after create", readErr)
	}

	switch {
	case writeErr != nil:
		kit.LostReply(&resp.Diagnostics, "sharing link", p, false)
	case !listed:
		resp.Diagnostics.AddError("DSM accepted the link, but did not show it",
			fmt.Sprintf("DSM answered the create with a link to %q, but its list of links could not confirm it. It is saved as tainted: "+
				"the next apply deletes it, if it is there, and creates it again.", p))
	case !done:
		kit.NotStored(&resp.Diagnostics, "sharing link", "protection, dates or access limit", false)
	}
}

func (r *fileStationSharingLinkResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, pathIdentityModel{Path: state.Path})...)
	}

	links, err := dsmfilestation.ListLinks(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing links", err)
		return
	}

	var (
		l     dsmfilestation.Link
		found bool
	)

	if !kit.Known(state.ID) {
		// An import knows the path only: exactly one link must be there.
		onPath := pathLinks(links, state.Path.ValueString())
		if len(onPath) > 1 {
			resp.Diagnostics.AddError("Several sharing links", fmt.Sprintf("DSM has %d sharing links to %q; the provider manages one per path. "+
				"Delete the others in DSM, then import again.", len(onPath), state.Path.ValueString()))

			return
		}

		if len(onPath) == 1 {
			l, found = onPath[0], true
		}
	} else {
		i := slices.IndexFunc(links, func(l dsmfilestation.Link) bool { return l.ID == state.ID.ValueString() })
		if i >= 0 {
			l, found = links[i], true
		}
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	// DSM's protection becomes the attributes that ask for it; a password
	// keeps its version, which nothing on DSM shows.
	state.Public = types.BoolValue(dsm.Deref(l.Protect) == dsmfilestation.ProtectNone)
	state.AllowedUsers, state.AllowedGroups = types.SetNull(types.StringType), types.SetNull(types.StringType)

	switch dsm.Deref(l.Protect) {
	case dsmfilestation.ProtectUser:
		state.AllowedUsers = nonEmptySet(l.Users, &resp.Diagnostics)
		state.AllowedGroups = nonEmptySet(l.Groups, &resp.Diagnostics)
		state.PasswordWOVersion = types.Int64Null()
	case dsmfilestation.ProtectPassword:
		if l.HasPassword != nil && !*l.HasPassword {
			// No password is set: plan to send it again.
			state.PasswordWOVersion = types.Int64Null()
		}
	default:
		state.PasswordWOVersion = types.Int64Null()
	}

	state.AvailableFrom, state.ExpiresAt = nonEmptyString(l.DateAvailable), nonEmptyString(l.DateExpired)

	state.AccessLimit = types.Int64Null()
	if l.ExpireTimes != nil && *l.ExpireTimes > 0 {
		state.AccessLimit = types.Int64Value(*l.ExpireTimes)
	}

	r.setState(ctx, &resp.State, resp.Identity, state, l, &resp.Diagnostics)
}

func nonEmptySet(names []string, diags *diag.Diagnostics) types.Set {
	if len(names) == 0 {
		return types.SetNull(types.StringType)
	}

	v, d := types.SetValueFrom(context.Background(), types.StringType, names)
	diags.Append(d...)

	return v
}

func nonEmptyString(p *string) types.String {
	if p == nil || *p == "" {
		return types.StringNull()
	}

	return types.StringValue(*p)
}

func (r *fileStationSharingLinkResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	settings := r.settings(ctx, plan, &resp.Diagnostics)

	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	c := r.data.Client
	p := state.Path.ValueString()

	l, found, err := dsmfilestation.FindLink(ctx, c, state.ID.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing link before update", err)
		return
	}

	if !found {
		// DSM answers an edit of a missing link with success; never send it.
		resp.Diagnostics.AddError("Sharing link is missing on DSM", fmt.Sprintf("DSM has no longer the link to %q. Refresh to see what Terraform plans next.", p))
		return
	}

	// The password goes with a new version, and whenever the link becomes
	// password-protected.
	var secret client.Secret
	if settings.Protect == dsmfilestation.ProtectPassword &&
		(!plan.PasswordWOVersion.Equal(state.PasswordWOVersion) || dsm.Deref(l.Protect) != dsmfilestation.ProtectPassword || l.HasPassword == nil || !*l.HasPassword) {
		secret = linkPassword(ctx, req.Config, &resp.Diagnostics)
	}

	writeErr := dsmfilestation.EditLink(ctx, c, l.ID, settings, secret)

	// DSM never shows a password, so an edit that carried one and did not
	// answer success cannot be confirmed: state keeps what it had, the prior
	// password_wo_version with it, and the next apply sends it again.
	if !secret.IsZero() && writeErr != nil {
		kit.AddError(&resp.Diagnostics, "Updating DSM sharing link", writeErr)
		resp.Diagnostics.AddError("The password may not have changed",
			fmt.Sprintf("DSM did not acknowledge the edit of the link to %q that carried the password. The prior password_wo_version is kept, "+
				"so the next apply sends the password again.", p))

		return
	}

	var shown dsmfilestation.Link

	ok := kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Updating DSM sharing link",
		Err:     writeErr,
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			l, found, err := dsmfilestation.FindLink(ctx, c, l.ID)
			shown = l

			return found && linkHolds(l, settings), err
		},
		NotStored: fmt.Sprintf("The link to %q does not show the configured protection, dates or access limit.", p),
	})

	if !ok {
		return
	}

	plan.ID = state.ID
	r.setState(ctx, &resp.State, resp.Identity, plan, shown, &resp.Diagnostics)
}

func (r *fileStationSharingLinkResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	c := r.data.Client
	id := state.ID.ValueString()

	_, found, err := dsmfilestation.FindLink(ctx, c, id)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM sharing link before delete", err)
		return
	}

	if !found {
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM sharing link",
		Err:     dsmfilestation.DeleteLink(ctx, c, id),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmfilestation.FindLink(ctx, c, id)
			return !found, err
		},
		AlreadyDone: func(err error) bool { return client.ErrorCode(err) == dsmfilestation.CodeBadParameter },
		NotStored:   fmt.Sprintf("The link to %q is still there.", state.Path.ValueString()),
	})
}

func (r *fileStationSharingLinkResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Unlike a file or folder, a shared folder itself can be shared.
	importBy(ctx, "path", client.CheckNASPath, req, resp)
}

// setState writes m with DSM's id, URL, status and kind of l.
func (r *fileStationSharingLinkResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationSharingLinkResourceModel, l dsmfilestation.Link, diags *diag.Diagnostics) {
	m.ID = types.StringValue(l.ID)
	m.Path = types.StringValue(l.Path)
	m.PasswordWO = types.StringNull()
	m.URL = types.StringPointerValue(l.URL)
	m.Status = types.StringPointerValue(l.Status)
	m.IsFolder = types.BoolPointerValue(l.IsFolder)

	if !kit.Known(m.Public) {
		m.Public = types.BoolValue(dsm.Deref(l.Protect) == dsmfilestation.ProtectNone)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: m.Path})...)
	}
}
