package container_test

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/emberstack/terraform-provider-synology/internal/testing/acctest"
	"github.com/emberstack/terraform-provider-synology/internal/testing/dsmfake"
)

const (
	imgAddr = "synology_container_image.test"
	imgRepo = "busybox"
	imgTag  = "1.36.1"
)

func imageConfig(f *dsmfake.Fake, tag, more string) string {
	return acctest.FakeConfig(f, fmt.Sprintf("\nresource \"synology_container_image\" \"test\" {\n  repository = %q\n  tag        = %q\n%s\n}\n", imgRepo, tag, more))
}

func imageThere(f *dsmfake.Fake, tag string, want bool) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if _, ok := f.DockerImage(imgRepo, tag); ok != want {
			return fmt.Errorf("image %s:%s present = %v, want %v", imgRepo, tag, ok, want)
		}

		return nil
	}
}

// noPullTasks checks that DSM holds no pull task: every pull's end was read.
func noPullTasks(f *dsmfake.Fake) resource.TestCheckFunc {
	return func(*terraform.State) error {
		if n := f.PullTasks(); n != 0 {
			return fmt.Errorf("DSM still holds %d pull tasks after the apply", n)
		}

		return nil
	}
}

func TestContainerImageLifecycle(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	var firstID string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             imageThere(f, imgTag, false),
		Steps: []resource.TestStep{
			{
				Config: imageConfig(f, imgTag, ""),
				Check: resource.ComposeAggregateTestCheckFunc(
					imageThere(f, imgTag, true),
					resource.TestMatchResourceAttr(imgAddr, "image_id", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
					resource.TestMatchResourceAttr(imgAddr, "digest", regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)),
					resource.TestCheckResourceAttr(imgAddr, "size", "4400000"),
					resource.TestCheckResourceAttr(imgAddr, "deletion_protection", "true"),
					dockerCalls(f, "SYNO.Docker.Image.pull_start", 1),
					func(s *terraform.State) error {
						firstID = s.RootModule().Resources[imgAddr].Primary.Attributes["image_id"]
						return nil
					},
				),
			},
			{
				ResourceName: imgAddr, ImportState: true, ImportStateId: imgRepo + ":" + imgTag, ImportStateVerify: true,
				ImportStateVerifyIdentifierAttribute: "repository", ImportStateVerifyIgnore: []string{"timeouts"},
			},
			{ResourceName: imgAddr, ImportState: true, ImportStateKind: resource.ImportBlockWithResourceIdentity},
			{
				// Destroy is refused while protected.
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`deletion_protection = true`),
			},
			{
				// The tag moved to a newer image: refresh shows the new id.
				PreConfig: func() { f.MoveDockerImageTag(imgRepo, imgTag) },
				Config:    imageConfig(f, imgTag, ""),
				Check: func(s *terraform.State) error {
					if id := s.RootModule().Resources[imgAddr].Primary.Attributes["image_id"]; id == firstID {
						return fmt.Errorf("image_id is still %s", id)
					}

					return nil
				},
			},
			{
				// A trigger change pulls again.
				Config: imageConfig(f, imgTag, "  pull_triggers = { day = \"1\" }\n  deletion_protection = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(imgAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(imgAddr, tfjsonpath.New("image_id")),
				}},
				Check: dockerCalls(f, "SYNO.Docker.Image.pull_start", 2),
			},
			{
				// A container uses it: destroy is refused, naming it.
				PreConfig:   func() { f.AddDockerContainer("tfacc-c1", imgRepo+":"+imgTag, false, false) },
				Config:      acctest.FakeConfig(f, ""),
				ExpectError: regexp.MustCompile(`(?s)used by tfacc-c1`),
			},
			{
				PreConfig: func() { f.RemoveDockerContainer("tfacc-c1") },
				Config:    acctest.FakeConfig(f, ""),
				Check:     imageThere(f, imgTag, false),
			},
		},
	})
}

// A tag comes off an image a container uses while the image has another one.
func TestContainerImageSecondTagInUse(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		CheckDestroy:             imageThere(f, imgTag, false),
		Steps: []resource.TestStep{
			{Config: imageConfig(f, imgTag, "  deletion_protection = false")},
			{
				PreConfig: func() {
					f.TagDockerImage(imgRepo, imgTag, "tfacc-second")
					f.AddDockerContainer("tfacc-c1", imgRepo+":"+imgTag, true, false)
				},
				Config: acctest.FakeConfig(f, ""),
				Check:  imageThere(f, "tfacc-second", true),
			},
		},
	})
}

func TestContainerImageRefusals(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerImage(imgRepo, imgTag)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: imageConfig(f, imgTag, ""), ExpectError: regexp.MustCompile(`(?s)already has image busybox:1.36.1.*import`)},
			{Config: imageConfig(f, "tfacc-missing", ""), ExpectError: regexp.MustCompile(`Docker image pull failed`)},
			{
				Config:      acctest.FakeConfig(f, "resource \"synology_container_image\" \"test\" {\n  repository = \"BusyBox\"\n  tag = \"1\"\n}\n"),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`Invalid repository`),
			},
			{Config: imageConfig(f, "a:b", ""), PlanOnly: true, ExpectError: regexp.MustCompile(`Invalid tag`)},
			{
				Config:        imageConfig(f, imgTag, ""),
				ResourceName:  imgAddr,
				ImportState:   true,
				ImportStateId: "busybox",
				ExpectError:   regexp.MustCompile(`Invalid import ID`),
			},
		},
	})
}

func TestContainerImageLostPull(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				// The reply to pull_start is lost but the pull ran: the
				// list decides, and the pull is not started again.
				PreConfig: func() { f.FailAfterOnce("SYNO.Docker.Image.pull_start", 117) },
				Config:    imageConfig(f, imgTag, "  deletion_protection = false"),
				Check: resource.ComposeAggregateTestCheckFunc(
					imageThere(f, imgTag, true),
					dockerCalls(f, "SYNO.Docker.Image.pull_start", 1),
				),
			},
			{
				// Deleted outside Terraform: pulled again.
				PreConfig: func() { f.RemoveDockerImage(imgRepo, imgTag) },
				Config:    imageConfig(f, imgTag, "  deletion_protection = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(imgAddr, plancheck.ResourceActionCreate),
				}},
				Check: resource.ComposeAggregateTestCheckFunc(imageThere(f, imgTag, true), dockerCalls(f, "SYNO.Docker.Image.pull_start", 2)),
			},
		},
	})
}

// pull_status answers 117, the code DSM uses for "busy", for a pull still
// running: three in a row do not end the wait, which ends when DSM reports
// the pull finished.
func TestContainerImagePullBusy(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetPullPolls(1)

	for range 3 {
		f.FailOnce("SYNO.Docker.Image.pull_status", 117)
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: imageConfig(f, imgTag, "  deletion_protection = false"),
			Check:  resource.ComposeAggregateTestCheckFunc(imageThere(f, imgTag, true), noPullTasks(f)),
		}},
	})
}

// A re-pull runs on a tag DSM already lists, so the image list cannot tell a
// pull that ended from one still running: a busy answer in the middle of a
// re-pull keeps the wait going while DSM still lists the task, and the apply
// ends only after DSM reported the pull's end.
func TestContainerImageRepullBusy(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: imageConfig(f, imgTag, "  deletion_protection = false")},
			{
				PreConfig: func() {
					f.SetPullPolls(2)
					f.FailOnce("SYNO.Docker.Image.pull_status", 117)
				},
				Config: imageConfig(f, imgTag, "  pull_triggers = { day = \"1\" }\n  deletion_protection = false"),
				Check:  noPullTasks(f),
			},
		},
	})
}

// When someone else, such as Container Manager's open UI, reads the reply
// that reports a pull's end, DSM forgets the task and pull_status answers
// 117 only. The wait ends at the first 117 once the task list no longer
// holds the task, and the image list decides: a pull that failed ends right
// away, not after more busy answers or when the timeout runs out. The reply
// without any task need not carry the admin list, as Container Manager's UI
// reads it.
func TestContainerImagePullEndReadElsewhere(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.ReadPullEndsElsewhere()
	f.SetEmptyPullTaskReply(map[string]any{})

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{
				Config:      imageConfig(f, "tfacc-missing", "  timeouts {\n    create = \"30s\"\n  }"),
				ExpectError: regexp.MustCompile(`Docker image pull failed`),
			},
			{
				Config: imageConfig(f, imgTag, "  deletion_protection = false"),
				Check:  imageThere(f, imgTag, true),
			},
		},
	})
}

// DSM lists the image all through a re-pull, so a re-pull that failed, whose
// reply was lost or that ran out of time is an error that keeps the prior
// triggers: the next apply pulls again.
func TestContainerImageRepullFails(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	const (
		unprotected = "  deletion_protection = false\n"
		trigger     = unprotected + "  pull_triggers = { day = \"1\" }\n"
	)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: imageConfig(f, imgTag, unprotected)},
			{
				PreConfig:   func() { f.FailOnce("SYNO.Docker.Image.pull_status", 1202) },
				Config:      imageConfig(f, imgTag, trigger),
				ExpectError: regexp.MustCompile(`Docker image pull failed`),
			},
			{
				PreConfig:   func() { f.FailAfterOnce("SYNO.Docker.Image.pull_start", 117) },
				Config:      imageConfig(f, imgTag, trigger),
				ExpectError: regexp.MustCompile(`Pulling Docker image`),
			},
			{
				PreConfig:   func() { f.SetPullPolls(1000) },
				Config:      imageConfig(f, imgTag, trigger+"  timeouts {\n    update = \"1s\"\n  }\n"),
				ExpectError: regexp.MustCompile(`(?s)Docker image pull did not finish.*timeouts\.update`),
			},
			{
				PreConfig: func() { f.SetPullPolls(0) },
				Config:    imageConfig(f, imgTag, trigger),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(imgAddr, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(imgAddr, tfjsonpath.New("image_id")),
				}},
				Check: resource.TestCheckResourceAttr(imgAddr, "pull_triggers.day", "1"),
			},
		},
	})
}

func TestContainerImageCreateTimesOut(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.SetPullPolls(1000)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config:      imageConfig(f, imgTag, "  timeouts {\n    create = \"1s\"\n  }"),
			ExpectError: regexp.MustCompile(`(?s)Docker image pull did not finish.*timeouts\.create`),
		}},
	})
}

// An update without a pull changes only settings DSM does not know, so a tag
// that moved since the plan does not fail it: the next refresh shows the move.
func TestContainerImageUpdateWithoutPull(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{
			{Config: imageConfig(f, imgTag, "")},
			{
				Config: imageConfig(f, imgTag, "  deletion_protection = false"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					acctest.BetweenPlanAndApply(func() { f.MoveDockerImageTag(imgRepo, imgTag) }),
				}},
				Check: resource.TestCheckResourceAttr(imgAddr, "deletion_protection", "false"),
			},
		},
	})
}

func TestContainerImagesDataSource(t *testing.T) {
	t.Parallel()

	f := dsmfake.New(t)
	f.AddDockerImage(imgRepo, imgTag)

	const ds = "data.synology_container_images.all"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: acctest.FakeFactories(f),
		Steps: []resource.TestStep{{
			Config: acctest.FakeConfig(f, `data "synology_container_images" "all" {}`),
			Check: resource.ComposeAggregateTestCheckFunc(
				resource.TestCheckResourceAttr(ds, "images.#", "1"),
				resource.TestCheckResourceAttr(ds, "images.0.repository", imgRepo),
				resource.TestCheckResourceAttr(ds, "images.0.tags.0", imgTag),
				resource.TestMatchResourceAttr(ds, "images.0.id", regexp.MustCompile(`^sha256:`)),
				resource.TestCheckResourceAttr(ds, "images.0.size", "4400000"),
				resource.TestCheckResourceAttrSet(ds, "images.0.created"),
			),
		}},
	})
}
