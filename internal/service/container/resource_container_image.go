package container

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	tfpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmcontainer "github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

var (
	_ resource.ResourceWithConfigure      = (*containerImageResource)(nil)
	_ resource.ResourceWithImportState    = (*containerImageResource)(nil)
	_ resource.ResourceWithIdentity       = (*containerImageResource)(nil)
	_ resource.ResourceWithModifyPlan     = (*containerImageResource)(nil)
	_ resource.ResourceWithValidateConfig = (*containerImageResource)(nil)
)

const (
	imageKind = "Docker image"

	defaultPullTimeout        = 30 * time.Minute
	defaultImageDeleteTimeout = 5 * time.Minute
)

var (
	// imageRepository is a Docker repository: lowercase path components,
	// with an optional registry host (and port) in front.
	imageRepository = regexp.MustCompile(`^(?:[a-zA-Z0-9.-]+(?::[0-9]+)?/)?[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|-+)[a-z0-9]+)*)*$`)
	imageTag        = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// NewContainerImageResource returns the synology_container_image resource.
func NewContainerImageResource() resource.Resource {
	return &containerImageResource{}
}

type containerImageResource struct {
	data *kit.ProviderData
}

type containerImageResourceModel struct {
	Repository         types.String   `tfsdk:"repository"`
	Tag                types.String   `tfsdk:"tag"`
	PullTriggers       types.Map      `tfsdk:"pull_triggers"`
	DeletionProtection types.Bool     `tfsdk:"deletion_protection"`
	ImageID            types.String   `tfsdk:"image_id"`
	Digest             types.String   `tfsdk:"digest"`
	Size               types.Int64    `tfsdk:"size"`
	Timeouts           timeouts.Value `tfsdk:"timeouts"`
}

type containerImageIdentityModel struct {
	Repository types.String `tfsdk:"repository"`
	Tag        types.String `tfsdk:"tag"`
}

func (r *containerImageResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_container_image"
}

func (r *containerImageResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A Docker image pulled by Container Manager (Container Manager > Image) from the active registry, by repository " +
			"and tag. Creating refuses an image DSM already has (import it instead). A tag can move to a newer image: refresh shows the " +
			"new `image_id`, and a change of `pull_triggers` pulls again. Deleting removes the tag, and the image with its last tag; it " +
			"is refused while a container uses the image. DSM deletes the images a Container Manager project used, this one included, when it " +
			"deletes the project; the next plan then pulls it again. This was seen with an image no other container used; whether DSM " +
			"keeps an image another container still uses is unverified. Pulls from a registry that needs a sign-in are not offered.",
		Attributes: map[string]schema.Attribute{
			"repository": schema.StringAttribute{
				Description: "Repository, as Container Manager lists it, such as `busybox` or `ghcr.io/owner/app`. Changing it replaces the image.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"tag": schema.StringAttribute{
				Description:   "Tag, such as `1.36.1`. Changing it replaces the image.",
				Required:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"pull_triggers": schema.MapAttribute{
				Description: "Arbitrary values; any change pulls the tag again, such as to fetch a newer image under a moving tag.",
				ElementType: types.StringType,
				Optional:    true,
			},
			"deletion_protection": schema.BoolAttribute{
				Description: "While true, Terraform refuses to delete the image. Defaults to true, because containers of other projects may need it.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
			"image_id": schema.StringAttribute{
				Description: "Docker's id for the image the tag names, such as `sha256:…`.",
				Computed:    true,
			},
			"digest": schema.StringAttribute{
				Description: "The image's digest in its registry, such as `sha256:…`, as DSM reports it; null when it reports none.",
				Computed:    true,
			},
			"size": schema.Int64Attribute{
				Description: "Size in bytes.",
				Computed:    true,
			},
		},
		Blocks: map[string]schema.Block{
			"timeouts": timeouts.Block(ctx, timeouts.Opts{Create: true, Update: true, Delete: true,
				CreateDescription: "Bounds a create, its pull included. Defaults to 30m.",
				UpdateDescription: "Bounds an update, its pull included. Defaults to 30m.",
				DeleteDescription: "Bounds a delete. Defaults to 5m."}),
		},
	}
}

func (r *containerImageResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"repository": identityschema.StringAttribute{Description: "Repository.", RequiredForImport: true},
			"tag":        identityschema.StringAttribute{Description: "Tag.", RequiredForImport: true},
		},
	}
}

func (r *containerImageResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	data, diags := kit.ProviderDataFrom(req.ProviderData)
	resp.Diagnostics.Append(diags...)
	r.data = data
}

func (r *containerImageResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config containerImageResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if v := config.Repository; known(v) && !imageRepository.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("repository"), "Invalid repository",
			"A repository is lowercase path components such as busybox or owner/app, optionally after a registry host such as ghcr.io/; "+
				"the tag goes in tag.")
	}

	if v := config.Tag; known(v) && !imageTag.MatchString(v.ValueString()) {
		resp.Diagnostics.AddAttributeError(tfpath.Root("tag"), "Invalid tag",
			"A tag is letters, digits, \"_\", \".\" and \"-\", at most 128, and does not start with \".\" or \"-\".")
	}
}

func (r *containerImageResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() {
		return
	}

	var state containerImageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if req.Plan.Raw.IsNull() {
		if !state.DeletionProtection.IsNull() && state.DeletionProtection.ValueBool() {
			resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(imageKind, reference(state)))
		}

		return
	}

	var plan containerImageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only a pull changes what DSM holds; without one the read values stay.
	if plan.PullTriggers.Equal(state.PullTriggers) {
		plan.ImageID, plan.Digest, plan.Size = state.ImageID, state.Digest, state.Size
	} else {
		plan.ImageID, plan.Digest, plan.Size = types.StringUnknown(), types.StringUnknown(), types.Int64Unknown()
	}

	resp.Diagnostics.Append(resp.Plan.Set(ctx, plan)...)
}

func reference(m containerImageResourceModel) string {
	return m.Repository.ValueString() + ":" + m.Tag.ValueString()
}

func (r *containerImageResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan containerImageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Create(ctx, defaultPullTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	repo, tag := plan.Repository.ValueString(), plan.Tag.ValueString()

	if _, exists, err := dsmcontainer.FindImage(ctx, c, repo, tag); err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker images before create", err)
		return
	} else if exists {
		resp.Diagnostics.AddAttributeError(tfpath.Root("tag"), "Docker image already exists",
			fmt.Sprintf("DSM already has image %s:%s. The provider never adopts an existing image; import it with an import block instead.", repo, tag))
		return
	}

	img, ok := r.pull(ctx, c, repo, tag, &resp.Diagnostics)
	if !ok {
		return
	}

	r.save(ctx, &resp.State, resp.Identity, plan, img, true, &resp.Diagnostics)
}

// pull pulls repository:tag and waits until DSM lists it. A pull whose reply
// was lost is not started again: the list decides.
func (r *containerImageResource) pull(ctx context.Context, c *client.Client, repo, tag string, diags *diag.Diagnostics) (dsmcontainer.Image, bool) {
	task, err := dsmcontainer.PullStart(ctx, c, repo, tag)
	if err != nil && !client.OutcomeUnknown(err) {
		kit.AddError(diags, "Pulling Docker image", err)
		return dsmcontainer.Image{}, false
	}

	if err == nil {
		// DSM forgets a task once anyone, such as Container Manager's open
		// UI, has read the status that reports its end, and then answers
		// with the code it also uses for "busy". So that answer alone never
		// ends the wait, and neither does the image list, which still shows
		// the old image during a re-pull: the wait ends once the list of
		// pull tasks no longer holds this one. The image list read after
		// the wait decides the outcome.
		finished, err := kit.Converge(ctx, time.Until(deadline(ctx)), func(ctx context.Context) (bool, error) {
			p, err := dsmcontainer.PullStatus(ctx, c, task)
			if err != nil || !p.Gone {
				return p.Ended(), err
			}

			listed, err := dsmcontainer.PullListed(ctx, c, task)

			return !listed && err == nil, err
		})

		switch {
		case err != nil:
			kit.AddError(diags, "Reading the pull of Docker image "+repo+":"+tag, err)
			return dsmcontainer.Image{}, false
		case !finished:
			diags.AddError("Docker image pull did not finish",
				fmt.Sprintf("DSM was still pulling %s:%s when the timeout ran out. The pull goes on in DSM; once Container Manager > Image "+
					"shows the image, import it, or raise timeouts.create and apply again after deleting it.", repo, tag))
			return dsmcontainer.Image{}, false
		}
	}

	var img dsmcontainer.Image

	shown, readErr := kit.Converge(ctx, r.data.Budget(readBackBudget), func(ctx context.Context) (bool, error) {
		i, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
		img = i

		return found, err
	})

	switch {
	case readErr != nil:
		kit.AddError(diags, "Reading DSM Docker images after the pull", readErr)
		return img, false
	case !shown && err != nil:
		kit.AddError(diags, "Pulling Docker image", err)
		return img, false
	case !shown:
		diags.AddError("Docker image pull failed",
			fmt.Sprintf("DSM finished pulling %s:%s, but does not list it: the repository or tag may not exist on the active registry, "+
				"the registry may need a sign-in, or it could not be reached. Container Manager > Image shows the same pull.", repo, tag))
		return img, false
	}

	return img, true
}

// deadline is ctx's deadline, or an hour from now.
func deadline(ctx context.Context) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d
	}

	return time.Now().Add(time.Hour)
}

func (r *containerImageResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state containerImageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	img, found, err := dsmcontainer.FindImage(ctx, r.data.Client, state.Repository.ValueString(), state.Tag.ValueString())
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker image", err)
		return
	}

	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	if state.DeletionProtection.IsNull() {
		state.DeletionProtection = types.BoolValue(true)
	}

	r.save(ctx, &resp.State, resp.Identity, state, img, state.ImageID.ValueString() != img.ID || state.Digest.IsNull(), &resp.Diagnostics)
}

func (r *containerImageResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state containerImageResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeout, diags := plan.Timeouts.Update(ctx, defaultPullTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	repo, tag := state.Repository.ValueString(), state.Tag.ValueString()

	if plan.PullTriggers.Equal(state.PullTriggers) {
		img, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
		if err != nil || !found {
			if err == nil {
				err = kit.Problemf("DSM no longer lists %s %s:%s", imageKind, repo, tag)
			}

			kit.AddError(&resp.Diagnostics, "Reading DSM Docker image", err)

			return
		}

		r.save(ctx, &resp.State, resp.Identity, plan, img, img.ID != state.ImageID.ValueString(), &resp.Diagnostics)

		return
	}

	// Until the pull is done, an error keeps the prior state, triggers
	// included, so the next apply pulls again.
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)

	img, ok := r.pull(ctx, c, repo, tag, &resp.Diagnostics)
	if !ok {
		return
	}

	r.save(ctx, &resp.State, resp.Identity, plan, img, true, &resp.Diagnostics)
}

func (r *containerImageResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state containerImageResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ref := reference(state)

	if state.DeletionProtection.IsNull() || state.DeletionProtection.ValueBool() {
		resp.Diagnostics.AddError("Deletion protection is on", kit.ProtectionDetail(imageKind, ref))
		return
	}

	timeout, diags := state.Timeouts.Delete(ctx, defaultImageDeleteTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	c := r.data.Client
	repo, tag := state.Repository.ValueString(), state.Tag.ValueString()

	img, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM Docker image before delete", err)
		return
	}

	if !found {
		return
	}

	containers, err := dsmcontainer.Containers(ctx, c)
	if err != nil {
		kit.AddError(&resp.Diagnostics, "Reading DSM containers before deleting the image", err)
		return
	}

	var users []string

	for _, x := range containers {
		if x.Image == ref || (x.ImageID != "" && x.ImageID == img.ID) {
			users = append(users, x.Name)
		}
	}

	if len(users) > 0 {
		resp.Diagnostics.AddError("Containers use the Docker image",
			fmt.Sprintf("Image %s is used by %s. Docker refuses to delete it until they are deleted: delete their projects first.", ref, strings.Join(users, ", ")))
		return
	}

	kit.Settle(ctx, &resp.Diagnostics, kit.Write{
		Summary: "Deleting DSM Docker image",
		Err:     dsmcontainer.DeleteImage(ctx, c, repo, tag),
		Budget:  r.data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmcontainer.FindImage(ctx, c, repo, tag)
			return !found, err
		},
		NotStored: fmt.Sprintf("Image %s is still listed.", ref),
	})
}

func (r *containerImageResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	repo, tag := "", ""

	if req.ID != "" {
		i := strings.LastIndex(req.ID, ":")
		if i <= 0 || i < strings.LastIndex(req.ID, "/") || i == len(req.ID)-1 {
			resp.Diagnostics.AddError("Invalid import ID", fmt.Sprintf("Import an image as repository:tag, such as busybox:1.36.1; got %q.", req.ID))
			return
		}

		repo, tag = req.ID[:i], req.ID[i+1:]
	} else if req.Identity != nil {
		var id containerImageIdentityModel

		resp.Diagnostics.Append(req.Identity.Get(ctx, &id)...)
		if resp.Diagnostics.HasError() {
			return
		}

		repo, tag = id.Repository.ValueString(), id.Tag.ValueString()
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, tfpath.Root("repository"), types.StringValue(repo))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, tfpath.Root("tag"), types.StringValue(tag))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, tfpath.Root("deletion_protection"), types.BoolValue(true))...)

	if resp.Identity != nil {
		resp.Diagnostics.Append(resp.Identity.Set(ctx, containerImageIdentityModel{Repository: types.StringValue(repo), Tag: types.StringValue(tag)})...)
	}
}

// save writes img to state and identity with m's configuration; with
// detail, it reads the digest again.
func (r *containerImageResource) save(ctx context.Context, state *tfsdk.State, identity *tfsdk.ResourceIdentity, m containerImageResourceModel, img dsmcontainer.Image, detail bool, diags *diag.Diagnostics) {
	m.ImageID = types.StringValue(img.ID)
	m.Size = types.Int64PointerValue(img.Size)

	if detail || m.Digest.IsUnknown() {
		m.Digest = types.StringNull()

		if d, err := dsmcontainer.GetImage(ctx, r.data.Client, reference(m)); err == nil && d.Digest != nil && *d.Digest != "" {
			m.Digest = types.StringValue(*d.Digest)
		}
	}

	diags.Append(state.Set(ctx, m)...)

	if identity != nil {
		diags.Append(identity.Set(ctx, containerImageIdentityModel{Repository: m.Repository, Tag: m.Tag})...)
	}
}
