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

// imageAttributes are the schema attributes of imageModel.
func imageAttributes(what string) map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description:   "The image's path.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"path": schema.StringAttribute{
			Description: "Path of the image file, starting with its shared folder, such as `/vm/" + what + ".iso`. Changing it renames " +
				"or moves the file in place; the destination folder must exist and the new path must be free. " +
				moveLimits("image", "with its configured content"),
			Required: true,
		},
		"create_parents": schema.BoolAttribute{
			Description: "Create missing parent folders when creating the image. Folders created that way are not managed by Terraform. Defaults to false.",
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(false),
		},
		"real_path": schema.StringAttribute{
			Description:   "The image's path on its volume, such as `/volume1/vm/" + what + ".iso`.",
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

func imageIdentitySchema(resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"path": identityschema.StringAttribute{
				Description:       "Path of the image file.",
				RequiredForImport: true,
			},
		},
	}
}

// planImage sets the computed attributes of a planned image: the digest and
// size of the image built from plain input, unknown while the input is, and
// for write-only input no digest and the size known only while nothing is
// sent again.
func planImage(plan *imageModel, state *imageModel, img []byte, known, writeOnly, resend bool, diags *diag.Diagnostics) {
	switch {
	case writeOnly:
		plan.MD5 = types.StringNull()
		plan.Size = types.Int64Unknown()

		if state != nil && !resend && state.MD5.IsNull() {
			plan.Size = state.Size
		}
	case known:
		if len(img) > client.MaxTransferBytes {
			diags.AddError("Image too large", fmt.Sprintf("The image is %s; the provider uploads files up to %s.",
				client.SizeText(len(img)), client.SizeText(client.MaxTransferBytes)))
		}

		plan.MD5, plan.Size = types.StringValue(md5Hex(img)), types.Int64Value(int64(len(img)))
	default:
		plan.MD5, plan.Size = types.StringUnknown(), types.Int64Unknown()
	}

	if state != nil {
		movePlan(state.Path, plan.Path, &plan.ID, &plan.RealPath, &plan.CreatedTime, diags)

		// DSM replaces a file it is sent again, with a new creation time.
		if resend || !plan.MD5.Equal(state.MD5) {
			plan.CreatedTime = types.StringUnknown()
		}
	}
}

// createImage uploads the image as a new file. It returns false when nothing
// is to be saved.
func createImage(ctx context.Context, c *client.Client, m *imageModel, img []byte, writeOnly bool, diags *diag.Diagnostics) bool {
	e := writeNewFile(ctx, c, m.Path.ValueString(), img, m.CreateParents.ValueBool(), diags)
	if e == nil {
		return false
	}

	setImage(m, *e, img, writeOnly)

	return true
}

// readImage refreshes m from DSM. It returns false when the resource leaves
// state (or stays held), and nothing more is to be read.
func readImage(ctx context.Context, c *client.Client, m *imageModel, writeOnly bool, removed func(), diags *diag.Diagnostics) bool {
	e, found, err := dsmfilestation.Stat(ctx, c, m.Path.ValueString())
	if err != nil {
		kit.AddError(diags, "Reading DSM image", err)
		return false
	}

	if !found {
		seen := !m.RealPath.IsNull() && !m.RealPath.IsUnknown()
		if !holdOrForget(ctx, c, m.Path.ValueString(), seen, diags) {
			removed()
		}

		return false
	}

	if e.IsDir {
		diags.AddError("A folder is where the image was", fmt.Sprintf("%q is a folder on DSM, not a file. Remove it in DSM, or remove this resource from Terraform.", e.Path))
		return false
	}

	if m.CreateParents.IsNull() || m.CreateParents.IsUnknown() {
		m.CreateParents = types.BoolValue(false)
	}

	m.ID, m.Path, m.RealPath, m.Size, m.CreatedTime = types.StringValue(e.Path), types.StringValue(e.Path), types.StringValue(e.RealPath), sizeValue(e), timeValue(e.CrTime)

	// Write-only input keeps no digest to compare with. Plain input, and an
	// import, read DSM's digest, which plans an upload when it differs.
	if writeOnly {
		return true
	}

	if !checkFileSize(e, diags) {
		return false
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
// it changed. It returns false when state keeps what it had; m holds the
// state to save otherwise. saved is called after a move, so that a failed
// upload keeps the new path.
func updateImage(ctx context.Context, data *kit.ProviderData, plan, state *imageModel, img []byte, writeOnly, resend bool, saved func(imageModel), diags *diag.Diagnostics) bool {
	c := data.Client
	p := state.Path.ValueString()

	if !plan.Path.Equal(state.Path) {
		_, leaf := dsmfilestation.Split(p)
		same := sameCrtime(c, state.CreatedTime, leaf)

		if !state.MD5.IsNull() {
			want := state.MD5.ValueString()
			same = sameContent(func(ctx context.Context, e dsmfilestation.Entry, _ place) (bool, error) {
				sum, err := fileDigest(ctx, c, e)
				return sum == want, err
			}, same)
		}

		moved, ok := relocate(ctx, data, p, plan.Path.ValueString(), false, same, diags)
		if moved.Path != "" {
			// State follows the image, also where a move stopped with it away
			// from its path in state.
			after := *state
			after.Path, after.ID = types.StringValue(moved.Path), types.StringValue(moved.Path)
			after.RealPath, after.CreatedTime = types.StringValue(moved.RealPath), timeValue(moved.CrTime)
			saved(after)
		}

		if !ok {
			return false
		}

		p = plan.Path.ValueString()
	}

	if plan.MD5.Equal(state.MD5) && !resend {
		e, found, err := dsmfilestation.Stat(ctx, c, p)
		if err != nil || !found {
			if err != nil {
				kit.AddError(diags, "Reading DSM image", err)
			} else {
				diags.AddError("Image is missing on DSM", fmt.Sprintf("DSM has no file at %q. Refresh to see what Terraform plans next.", p))
			}

			return false
		}

		plan.ID, plan.RealPath = planned(plan.ID, types.StringValue(e.Path)), planned(plan.RealPath, types.StringValue(e.RealPath))
		plan.Size, plan.CreatedTime = planned(plan.Size, sizeValue(e)), planned(plan.CreatedTime, timeValue(e.CrTime))
		plan.MD5 = state.MD5

		return true
	}

	e := rewriteFile(ctx, c, p, img, diags)
	if e == nil {
		return false
	}

	setImage(plan, *e, img, writeOnly)

	return true
}

// setImage fills the observed attributes after a write of img.
func setImage(m *imageModel, e dsmfilestation.Entry, img []byte, writeOnly bool) {
	m.ID, m.Path, m.RealPath, m.Size, m.CreatedTime = types.StringValue(e.Path), types.StringValue(e.Path), types.StringValue(e.RealPath), sizeValue(e), timeValue(e.CrTime)

	m.MD5 = types.StringNull()
	if !writeOnly {
		m.MD5 = types.StringValue(md5Hex(img))
	}
}

// setImageIdentity sets the identity to the image's path.
func setImageIdentity(ctx context.Context, identity *tfsdk.ResourceIdentity, p types.String, diags *diag.Diagnostics) {
	if identity != nil {
		diags.Append(identity.Set(ctx, pathIdentityModel{Path: p})...)
	}
}

// writeOnlyValue reads a write-only attribute from the configuration.
func writeOnlyValue(ctx context.Context, config tfsdk.Config, name string, diags *diag.Diagnostics) types.String {
	var v types.String
	diags.Append(config.GetAttribute(ctx, path.Root(name), &v)...)

	return v
}
