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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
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
		Description: "A File Station sharing link to a file or folder. DSM makes the link's URL from a random id, and anyone who " +
			"has the URL can open a link that has no other protection: the id is a bearer secret. So a link must be protected, " +
			"by a password or by DSM accounts, unless `public` is set to true deliberately; `id` and `url` are sensitive, and " +
			"the resource is identified and imported by `path`, so the id never appears in an identity, an import block or a " +
			"diagnostic. Terraform still keeps `id` and `url` in state, which must be protected like any secret store. One managed " +
			"link per path: creating refuses a path that already has a File Station link (import it instead). Any change but the " +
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
					"it again. Sent on create, whenever `password_wo_version` changes, and when the link becomes password-protected.",
				Optional:  true,
				Sensitive: true,
				WriteOnly: true,
			},
			"password_wo_version": schema.Int64Attribute{
				Description: "Version of `password_wo`. Change it to send the password again. Required with `password_wo`.",
				Optional:    true,
			},
			"allowed_users": schema.SetAttribute{
				Description: "DSM users who may open the link after signing in. With `allowed_groups`, protects the link by account.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"allowed_groups": schema.SetAttribute{
				Description: "DSM groups whose members may open the link after signing in.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"public": schema.BoolAttribute{
				Description: "Set to true to share without a password or account: anyone with the URL opens the link. Defaults to false. " +
					"Set exactly one protection: `password_wo`, `allowed_users` and `allowed_groups`, or `public = true`.",
				Optional: true,
				Computed: true,
				Default:  booldefault.StaticBool(false),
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

	if !config.Path.IsNull() && !config.Path.IsUnknown() {
		if why := client.CheckNASPath(config.Path.ValueString()); why != "" {
			resp.Diagnostics.AddAttributeError(path.Root("path"), "Invalid path", "path "+why+".")
		}
	}

	password, accounts := !config.PasswordWO.IsNull(), !config.AllowedUsers.IsNull() || !config.AllowedGroups.IsNull()
	public := config.Public.ValueBool()

	switch n := countTrue(password, accounts, public); {
	case n > 1:
		resp.Diagnostics.AddError("Conflicting protection", "Set exactly one protection: password_wo, allowed_users and allowed_groups, or public = true.")
	case n == 0 && !config.Public.IsUnknown() && !config.PasswordWO.IsUnknown():
		resp.Diagnostics.AddError("Missing protection",
			"A sharing link's URL opens it for anyone who has it, so protect it with password_wo, or with allowed_users or allowed_groups. "+
				"Set public = true to share without protection deliberately.")
	}

	switch {
	case password && config.PasswordWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("password_wo_version"), "Missing password_wo_version",
			"password_wo is never stored, so the provider sends it only when password_wo_version changes. Set it, for example to 1.")
	case !password && !config.PasswordWOVersion.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("password_wo_version"), "password_wo_version without password_wo", "password_wo_version only applies to password_wo.")
	}

	for name, set := range map[string]types.Set{"allowed_users": config.AllowedUsers, "allowed_groups": config.AllowedGroups} {
		if !set.IsNull() && !set.IsUnknown() && len(set.Elements()) == 0 {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Empty list", name+" must name at least one account, or be left out.")
		}
	}

	for name, v := range map[string]types.String{"available_from": config.AvailableFrom, "expires_at": config.ExpiresAt} {
		if v.IsNull() || v.IsUnknown() {
			continue
		}

		if _, err := time.Parse(linkTimeLayout, v.ValueString()); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid date", name+" must be YYYY-MM-DD HH:MM:SS, such as 2030-12-31 23:59:59.")
		}
	}

	if v := config.AccessLimit; !v.IsNull() && !v.IsUnknown() && (v.ValueInt64() < 1 || v.ValueInt64() > maxAccessLimit) {
		resp.Diagnostics.AddAttributeError(path.Root("access_limit"), "Invalid access limit", fmt.Sprintf("access_limit must be 1 to %d; leave it out for no limit.", maxAccessLimit))
	}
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
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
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
		!plan.PasswordWOVersion.IsNull() || (plan.AllowedUsers.IsNull() && plan.AllowedGroups.IsNull()) || !known(state.ID) {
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

func known(v interface {
	IsNull() bool
	IsUnknown() bool
},
) bool {
	return !v.IsNull() && !v.IsUnknown()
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

// shows reports whether DSM's link l holds settings s.
func shows(l dsmfilestation.Link, s dsmfilestation.LinkSettings) bool {
	users, groups := slices.Clone(l.Users), slices.Clone(l.Groups)
	slices.Sort(users)
	slices.Sort(groups)

	ok := ptrString(l.Protect) == s.Protect && ptrString(l.DateAvailable) == s.DateAvailable && ptrString(l.DateExpired) == s.DateExpired &&
		l.ExpireTimes != nil && *l.ExpireTimes == s.ExpireTimes

	switch s.Protect {
	case dsmfilestation.ProtectPassword:
		return ok && l.HasPassword != nil && *l.HasPassword
	case dsmfilestation.ProtectUser:
		return ok && slices.Equal(users, nonNil(s.Users)) && slices.Equal(groups, nonNil(s.Groups))
	}

	return ok
}

func ptrString(p *string) string {
	if p == nil {
		return ""
	}

	return *p
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}

// password returns password_wo from the configuration.
func password(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) client.Secret {
	v := writeOnlyValue(ctx, config, "password_wo", diags)
	if v.IsNull() || v.IsUnknown() || v.ValueString() == "" {
		return client.Secret{}
	}

	return client.NewSecret(v.ValueString())
}

// pathLinks returns DSM's File Station links on p.
func pathLinks(links []dsmfilestation.Link, p string) []dsmfilestation.Link {
	var out []dsmfilestation.Link

	for _, l := range links {
		if l.Path == p && (l.Project == nil || *l.Project == dsmfilestation.FileStationLinks) {
			out = append(out, l)
		}
	}

	return out
}

func (r *fileStationSharingLinkResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan fileStationSharingLinkResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	settings := r.settings(ctx, plan, &resp.Diagnostics)
	secret := password(ctx, req.Config, &resp.Diagnostics)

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

		return found && shows(l, settings), err
	})

	switch {
	case readErr != nil:
		kit.CreatedUnread(&resp.Diagnostics, "sharing link", p, readErr)
		return
	case shown.ID == "":
		resp.Diagnostics.AddError("DSM accepted the link, but did not show it", fmt.Sprintf("DSM lists no new link to %q.", p))
		return
	}

	r.setState(ctx, &resp.State, resp.Identity, plan, shown, &resp.Diagnostics)

	switch {
	case writeErr != nil:
		kit.LostReply(&resp.Diagnostics, "sharing link", p, false)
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

	if state.ID.IsNull() || state.ID.IsUnknown() {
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
	state.Public = types.BoolValue(ptrString(l.Protect) == dsmfilestation.ProtectNone)
	state.AllowedUsers, state.AllowedGroups = types.SetNull(types.StringType), types.SetNull(types.StringType)

	switch ptrString(l.Protect) {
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
		(!plan.PasswordWOVersion.Equal(state.PasswordWOVersion) || ptrString(l.Protect) != dsmfilestation.ProtectPassword || l.HasPassword == nil || !*l.HasPassword) {
		secret = password(ctx, req.Config, &resp.Diagnostics)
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

			return found && shows(l, settings), err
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
	p := req.ID
	if p == "" && req.Identity != nil {
		var identity pathIdentityModel
		resp.Diagnostics.Append(req.Identity.Get(ctx, &identity)...)
		p = identity.Path.ValueString()
	}

	if why := client.CheckNASPath(p); why != "" {
		resp.Diagnostics.AddError("Invalid import path", "Import a sharing link by the path it shares, starting with its shared folder; it "+why+".")
		return
	}

	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("path"), path.Root("path"), req, resp)
}

// setState writes m with DSM's id, URL, status and kind of l.
func (r *fileStationSharingLinkResource) setState(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m fileStationSharingLinkResourceModel, l dsmfilestation.Link, diags *diag.Diagnostics) {
	m.ID = types.StringValue(l.ID)
	m.Path = types.StringValue(l.Path)
	m.PasswordWO = types.StringNull()
	m.URL = types.StringPointerValue(l.URL)
	m.Status = types.StringPointerValue(l.Status)
	m.IsFolder = types.BoolPointerValue(l.IsFolder)

	if m.Public.IsNull() || m.Public.IsUnknown() {
		m.Public = types.BoolValue(false)
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: m.Path})...)
	}
}
