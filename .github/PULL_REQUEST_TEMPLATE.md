## What changed

<!-- One or two sentences. Which types or layers, and why. -->

## Release impact

**A merge that changes Go code, `go.mod`/`go.sum`, `docs/`, the registry manifest or
`.goreleaser.yml` publishes a signed version to the Terraform Registry.** There is no staging branch
between this pull request and a consumer's `terraform init`. README, design, CI and repository
changes do not release; they ride out with the next one. Pick one:

- [ ] **Additive**: a new type, a new optional attribute with a default. Title it `feat:`; ships as a
      minor.
- [ ] **Internal or corrective**: a fix, a refactor, docs, a dependency bump. Ships as a patch.
- [ ] **Breaking**: renamed or removed an attribute, changed a default, an identity, an import ID or
      what private state holds, or refused a value that was accepted before. Mark it, and it ships as
      a minor: consumers pinned `~> 0.N.0` do not get it until they opt in.

> ⚠️ Mark a break with `!` in the title (`fix!:`, `feat(share)!:`) or a `BREAKING CHANGE:` line in
> the commit body. Unmarked, it ships as a patch and reaches every consumer on their next
> `init -upgrade`. A `!` counts only at the start of a line: the squashed commit's subject is this
> pull request's title when it has two or more commits.

## Checks run locally

- [ ] `task fmt`, `task lint`, `task test`
- [ ] `task docs:check`
- [ ] `terraform fmt -check -recursive examples`
- [ ] `bash .github/scripts/scan-diff.sh <last release tag>`: no real IPv4 or e-mail address. Names of
      hosts, accounts and shared folders it cannot tell: read the diff for those
- [ ] A change to the client, a family, a method or the fake: `task test-acc-write` on a **test**
      DSM, and a new recording and pin when DSM's replies differ from the pinned shapes
- [ ] New type: schema descriptions, examples, `task docs` and the family table in
      `design/architecture.md` (see
      [adding an API family or resource](https://github.com/emberstack/terraform-provider-synology/blob/main/DEVELOPMENT.md#adding-an-api-family-or-resource))

## Anything reviewers should look at twice

<!-- The NAS binding, `deletion_protection`, the write guard, plan modifiers, private state, deliberately unmanaged settings. Delete if none. -->
