package container

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	"github.com/emberstack/terraform-provider-synology/internal/dsm"
)

// Image is one Docker image as Container Manager lists it: one entry per
// image id, with every tag it carries.
type Image struct {
	ID         string
	Repository string
	Tags       []string
	// Size is in bytes; Created is a Unix time. Nil when DSM leaves them
	// out.
	Size    *int64
	Created *int64
}

// HasTag reports whether the image carries tag.
func (i Image) HasTag(tag string) bool {
	return slices.Contains(i.Tags, tag)
}

// Images returns every image, sorted by repository and id.
func Images(ctx context.Context, c *client.Client) ([]Image, error) {
	var data json.RawMessage

	if err := c.Call(ctx, MethodImageList, client.Params{"limit": -1, "offset": 0, "show_dsm": false}, &data); err != nil {
		return nil, err
	}

	items, err := dsm.DecodeList(MethodImageList, data, "images")
	if err != nil {
		return nil, err
	}

	out := make([]Image, 0, len(items))

	for _, o := range items {
		img, err := decodeImage(o)
		if err != nil {
			return nil, err
		}

		out = append(out, img)
	}

	slices.SortFunc(out, func(a, b Image) int {
		if c := strings.Compare(a.Repository, b.Repository); c != 0 {
			return c
		}

		return strings.Compare(a.ID, b.ID)
	})

	return out, nil
}

// decodeImage reads one item of the image list. The tags identify an image, so
// tags that do not decode are an error; null, as on an untagged image, is none.
func decodeImage(o dsm.Object) (Image, error) {
	id, repo := o.String("id"), o.String("repository")
	if id == nil || *id == "" || repo == nil {
		return Image{}, unexpected(MethodImageList, "an image lacks its id or repository")
	}

	img := Image{ID: *id, Repository: *repo, Size: o.Int("size"), Created: o.Int("created")}

	if raw, ok := o["tags"]; ok {
		if err := json.Unmarshal(raw, &img.Tags); err != nil {
			return Image{}, unexpected(MethodImageList, "an image's tags are not a list of strings")
		}
	}

	slices.Sort(img.Tags)

	return img, nil
}

// FindImage returns the image that carries repository:tag, or found=false.
func FindImage(ctx context.Context, c *client.Client, repository, tag string) (Image, bool, error) {
	images, err := Images(ctx, c)
	if err != nil {
		return Image{}, false, err
	}

	for _, img := range images {
		if img.Repository == repository && img.HasTag(tag) {
			return img, true, nil
		}
	}

	return Image{}, false, nil
}

// ImageDetail is what get adds to the list: the digest of a pulled image.
type ImageDetail struct {
	ID     string
	Digest *string
}

// GetImage reads the image ref, an image id or a repository:tag reference.
// DSM answers CodeImageUnknown for an image it does not have.
func GetImage(ctx context.Context, c *client.Client, ref string) (ImageDetail, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodImageGet, client.Params{"identity": ref}, &data); err != nil {
		return ImageDetail{}, err
	}

	id := data.String("id")
	if id == nil || *id == "" {
		return ImageDetail{}, unexpected(MethodImageGet, "the reply lacks the image's id")
	}

	return ImageDetail{ID: *id, Digest: data.String("digest")}, nil
}

// PullStart starts pulling repository:tag from the active registry and
// returns the task's id; PullStatus follows it.
func PullStart(ctx context.Context, c *client.Client, repository, tag string) (string, error) {
	var data struct {
		TaskID *string `json:"task_id"`
	}

	err := c.Call(ctx, MethodImagePullStart, client.Params{
		"repository": repository,
		"tag":        tag,
		"registry":   "",
		"username":   "",
		"password":   "",
	}, &data)
	if err != nil {
		return "", err
	}

	if data.TaskID == nil || *data.TaskID == "" {
		return "", unexpected(MethodImagePullStart, "the reply has no task id")
	}

	return *data.TaskID, nil
}

// Pull is a pull's progress.
type Pull struct {
	// Finished is set once, in the first reply after the pull ended.
	Finished bool
	// Failed is set once, in the first reply after a pull that failed, such
	// as of a tag the registry does not have: CodeImageUnknown.
	Failed bool
	// Gone is CodeGone. DSM answers it for a task it forgot, after the one
	// reply that reported the end, which anyone may have read, such as
	// Container Manager's UI; but it also means "busy", so it does not end a
	// pull by itself: PullListed decides.
	Gone bool
}

// Ended reports whether the reply reported the pull's end.
func (p Pull) Ended() bool { return p.Finished || p.Failed }

// PullStatus reads a pull's progress. A reply without finished is a pull
// still running.
func PullStatus(ctx context.Context, c *client.Client, taskID string) (Pull, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodImagePullStatus, client.Params{"task_id": taskID}, &data); err != nil {
		switch client.ErrorCode(err) {
		case CodeImageUnknown:
			return Pull{Failed: true}, nil
		case CodeGone:
			return Pull{Gone: true}, nil
		}

		return Pull{}, err
	}

	return Pull{Finished: dsm.IsTrue(data.Bool("finished"))}, nil
}

// PullListed reports whether DSM still holds the pull task taskID: from
// pull_start until someone reads the status that reports its end. A task
// pull_status answers 117 for while it is listed is still running. DSM
// answers {admin: null} without any task; a reply without data or without the
// admin list lists no task either, as Container Manager's UI reads it.
func PullListed(ctx context.Context, c *client.Client, taskID string) (bool, error) {
	var data dsm.Object

	if err := c.Call(ctx, MethodPullTasks, client.Params{"task_id_prefix": "SYNO_DOCKER_IMAGE_PULL", "extra_group_tasks": []string{"admin"}}, &data); err != nil {
		return false, err
	}

	var tasks []string

	if raw, ok := data["admin"]; ok {
		if err := json.Unmarshal(raw, &tasks); err != nil {
			return false, unexpected(MethodPullTasks, "the admin list is not a list of task ids")
		}
	}

	return slices.Contains(tasks, taskID), nil
}

// DeleteImage removes the tag repository:tag, and the image with its last
// tag. DSM answers CodeImageDeleteFailed (Docker refused) while a container
// uses it, and for a tag it does not have.
func DeleteImage(ctx context.Context, c *client.Client, repository, tag string) error {
	return c.Call(ctx, MethodImageDelete, client.Params{
		"images": []map[string]any{{"repository": repository, "tags": []string{tag}}},
	}, nil)
}
