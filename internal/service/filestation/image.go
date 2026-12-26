package filestation

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// The ISO image resources share their file lifecycle: the image is built in
// the provider from the configuration, byte for byte the same for the same
// inputs, uploaded as a file, and compared by its MD5 digest.

// imageModel holds the attributes every image resource has.
type imageModel struct {
	ID            types.String `tfsdk:"id"`
	Path          types.String `tfsdk:"path"`
	CreateParents types.Bool   `tfsdk:"create_parents"`
	RealPath      types.String `tfsdk:"real_path"`
	Size          types.Int64  `tfsdk:"size"`
	MD5           types.String `tfsdk:"md5"`
	CreatedTime   types.String `tfsdk:"created_time"`
}

// observe takes what DSM shows of the image file: everything but its digest.
func (m *imageModel) observe(e dsmfilestation.Entry) {
	m.ID, m.Path, m.RealPath = types.StringValue(e.Path), types.StringValue(e.Path), types.StringValue(e.RealPath)
	m.Size, m.CreatedTime = sizeValue(e), timeValue(e.CrTime)
}

// imageContent is the image a configuration asks for.
type imageContent struct {
	// bytes is the image, once every input is known.
	bytes []byte
	known bool
	// writeOnly is whether an input is write-only: no digest of the image is
	// kept then.
	writeOnly bool
	// resend sends the image again although no digest shows a change.
	resend bool
}

// digest is the image's MD5 as state holds it: null for write-only input.
func (c imageContent) digest() types.String {
	if c.writeOnly {
		return types.StringNull()
	}

	return types.StringValue(md5Hex(c.bytes))
}

// imageAttributes are the schema attributes of imageModel. exampleName is the
// image's name in their examples, without its extension.
func imageAttributes(exampleName string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description:   "The image's path.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"path": schema.StringAttribute{
			Description: "Path of the image file, starting with its shared folder, such as `/vm/" + exampleName + ".iso`. Changing it renames " +
				"or moves the file in place; the destination folder must exist and the new path must be free. " +
				moveNote("image"),
			Required: true,
		},
		"create_parents": schema.BoolAttribute{
			Description: "Create missing parent folders when creating the image. Folders created that way are not managed by Terraform. Defaults to false.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(false),
		},
		"real_path": schema.StringAttribute{
			Description:   "The image's path on its volume, such as `/volume1/vm/" + exampleName + ".iso`.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"size": schema.Int64Attribute{
			Description: "The image's size in bytes.",
			Computed:    true,
		},
		"md5": schema.StringAttribute{
			Description: "Lowercase hex MD5 digest of the image, known at plan time from the configuration. A different digest on DSM, " +
				"as after an edit outside Terraform, plans an update that uploads the image again. Null with write-only input.",
			Computed: true,
		},
		"created_time": schema.StringAttribute{
			Description: "When DSM created the image file, in RFC 3339 UTC. A rename or move keeps it; a move to another shared folder plans " +
				"it as known after the move, since DSM copies between volumes. The provider recognises an image that a parent folder's " +
				"move took to its new path by its content, together with this time when the image is found half way through a move, " +
				"and by this time alone when `md5` is null; an entry it does not recognise there is refused, never adopted. An update " +
				"that uploads nothing returns the `created_time`, `real_path` and `size` it " +
				"planned, so a plan made with `-refresh=false` after a change in DSM still applies, and the next refresh shows the change.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
	}
}

// imageResource is what the image resources share: all that needs no more of
// their models than the image file's attributes.
type imageResource struct {
	data *kit.ProviderData
}

func (r *imageResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{
				Description:       "Path of the image file.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *imageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *imageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var p, created types.String
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("path"), &p)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("created_time"), &created)...)
	if resp.Diagnostics.HasError() {
		return
	}

	deleteFile(ctx, r.data, p.ValueString(), created, &resp.Diagnostics)
}

func (r *imageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importPath(ctx, req, resp)
}

// planImage sets the computed attributes of a planned image: the digest and
// size of the image built from plain input, unknown while the input is, and
// for write-only input no digest and the size known only while nothing is
// sent again.
func planImage(plan, state *imageModel, content imageContent, diags *diag.Diagnostics) {
	if len(content.bytes) > client.MaxTransferBytes {
		diags.AddError("Image too large", fmt.Sprintf("The image is %s; the provider uploads files up to %s.",
			client.SizeText(len(content.bytes)), client.SizeText(client.MaxTransferBytes)))
	}

	switch {
	case content.writeOnly:
		plan.MD5 = types.StringNull()
		plan.Size = types.Int64Unknown()

		if state != nil && !content.resend && state.MD5.IsNull() {
			plan.Size = state.Size
		}
	case content.known:
		plan.MD5, plan.Size = content.digest(), types.Int64Value(int64(len(content.bytes)))
	default:
		plan.MD5, plan.Size = types.StringUnknown(), types.Int64Unknown()
	}

	if state != nil {
		movePlan(state.Path, plan.Path, &plan.ID, &plan.RealPath, &plan.CreatedTime, diags)

		// DSM replaces a file it is sent again, with a new creation time.
		if content.resend || !plan.MD5.Equal(state.MD5) {
			plan.CreatedTime = types.StringUnknown()
		}
	}
}

// createImage uploads the image as a new file. It returns false when nothing
// is to be saved.
func createImage(ctx context.Context, c *client.Client, m *imageModel, content imageContent, diags *diag.Diagnostics) bool {
	e := writeNewFile(ctx, c, m.Path.ValueString(), content.bytes, m.CreateParents.ValueBool(), diags)
	if e == nil {
		return false
	}

	m.observe(*e)
	m.MD5 = content.digest()

	return true
}

// readImage refreshes m from DSM. It returns false when the resource leaves
// state (or stays held), and nothing more is to be read. Of content, only
// writeOnly counts.
func readImage(ctx context.Context, c *client.Client, m *imageModel, content imageContent, removed func(), diags *diag.Diagnostics) bool {
	e, found, err := dsmfilestation.Stat(ctx, c, m.Path.ValueString())
	if err != nil {
		kit.AddError(diags, "Reading DSM image", err)
		return false
	}

	if !found {
		if !holdOrForget(ctx, c, m.Path.ValueString(), kit.Known(m.RealPath), diags) {
			removed()
		}

		return false
	}

	if e.IsDir {
		diags.AddError("A folder is where the image was", fmt.Sprintf("%q is a folder on DSM, not a file. Remove it in DSM, or remove this resource from Terraform.", e.Path))
		return false
	}

	if !kit.Known(m.CreateParents) {
		m.CreateParents = types.BoolValue(false)
	}

	m.observe(e)

	// Write-only input keeps no digest to compare with. Plain input, and an
	// import, read DSM's digest, which plans an upload when it differs. The
	// digest of a file over the transfer limit is DSM's own: another file at
	// the path, however large, is a change like any other.
	if content.writeOnly {
		return true
	}

	sum, err := fileDigest(ctx, c, e)
	if err != nil {
		kit.AddError(diags, "Reading DSM image", err)
		return false
	}

	m.MD5 = types.StringValue(sum)

	return true
}

// updateImage moves the image when its path changed and uploads it again when
// it changed. It returns false when state keeps what it had; plan holds the
// state to save otherwise. saved is called after a move, so that a failed
// upload keeps the new path.
func updateImage(ctx context.Context, data *kit.ProviderData, plan, state *imageModel, content imageContent, saved func(imageModel), diags *diag.Diagnostics) bool {
	c := data.Client
	p := state.Path.ValueString()

	if !plan.Path.Equal(state.Path) {
		res := move{
			data: data, oldPath: p, newPath: plan.Path.ValueString(), same: sameImage(c, state),
		}.relocate(ctx, diags)

		if res.outcome != moveNone {
			// State follows the image, also where a move stopped with it away
			// from its path in state.
			after := *state
			after.observe(res.entry)
			saved(after)
		}

		if res.outcome != moveDone {
			return false
		}

		p = plan.Path.ValueString()
	}

	if plan.MD5.Equal(state.MD5) && !content.resend {
		e, found, err := dsmfilestation.Stat(ctx, c, p)
		if err != nil {
			kit.AddError(diags, "Reading DSM image", err)
			return false
		}

		if !found && refuseUnlessShareThere(ctx, c, p, "updated", diags) {
			return false
		}

		if !found || e.IsDir {
			diags.AddError("Image is missing on DSM", fmt.Sprintf("DSM has no file at %q. Refresh to see what Terraform plans next.", p))
			return false
		}

		plan.ID, plan.RealPath = plannedOrObserved(plan.ID, types.StringValue(e.Path)), plannedOrObserved(plan.RealPath, types.StringValue(e.RealPath))
		plan.Size, plan.CreatedTime = plannedOrObserved(plan.Size, sizeValue(e)), plannedOrObserved(plan.CreatedTime, timeValue(e.CrTime))

		return true
	}

	e := rewriteFile(ctx, c, p, content.bytes, diags)
	if e == nil {
		return false
	}

	plan.observe(*e)
	plan.MD5 = content.digest()

	return true
}

// sameImage recognises the image at a new path after a move made outside its
// resource: by its digest when state has one (and half way through a move, by
// creation time too), otherwise by creation time.
func sameImage(c *client.Client, state *imageModel) sameObject {
	_, leaf := dsmfilestation.Split(state.Path.ValueString())
	byTime := sameCrtime(c, state.CreatedTime, leaf)

	if state.MD5.IsNull() {
		return byTime
	}

	want := state.MD5.ValueString()

	return sameContent(func(ctx context.Context, e dsmfilestation.Entry, _ place) (bool, error) {
		sum, err := fileDigest(ctx, c, e)
		return sum == want, err
	}, byTime)
}

// setImageIdentity sets the identity to the image's path.
func setImageIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, p types.String, diags *diag.Diagnostics) {
	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: p})...)
	}
}
