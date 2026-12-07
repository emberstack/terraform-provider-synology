package container_test

import (
	"context"
	"testing"

	"github.com/emberstack/terraform-provider-synology/internal/dsm/container"
	"github.com/emberstack/terraform-provider-synology/internal/dsm/dsmtest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

// DSM answers the pull-task list without any task with {admin: null}.
// Container Manager's UI also reads a reply without data, without the admin
// list, or with an empty one as no task, and so does PullListed, rather than
// failing the pull's wait.
func TestPullListedEmptyReplies(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		data any
	}{
		{"no data", nil},
		{"no admin list", map[string]any{}},
		{"null admin list", map[string]any{"admin": nil}},
		{"empty admin list", map[string]any{"admin": []any{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := dsmfake.New(t)
			f.SetEmptyPullTaskReply(tc.data)

			c, _ := dsmtest.FakeClient(t, f)
			t.Cleanup(func() { _ = c.Close(context.Background()) })

			listed, err := container.PullListed(context.Background(), c, "@administrators/SYNO_DOCKER_IMAGE_PULL0000000000000001")
			if err != nil || listed {
				t.Fatalf("PullListed = %v, %v; want not listed, no error", listed, err)
			}
		})
	}
}
