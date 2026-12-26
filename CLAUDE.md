# CLAUDE.md

Guidance for Claude Code (claude.ai/code) when working in this repository.

A Terraform provider for Synology DSM, written in Go on the Terraform Plugin Framework.
[README.md](README.md) introduces it, the generated [docs/](docs/) say what each type manages and how
the provider behaves, [DEVELOPMENT.md](DEVELOPMENT.md) says how to build, test and release it, and
[design/architecture.md](design/architecture.md) why it is built the way it is. Read
DEVELOPMENT.md before changing code; this file carries only the rules that decide whether a change
is safe.

## Rules

1. **Public repository: keep consumer identifiers out.** No real hostnames, IP addresses, domains,
   DSM account or shared-folder names, serials or downstream paths, in code, docs, examples or
   fixtures. Use `dsm.test`, `nas.example.com` and `tfacc-` objects.
2. **Acceptance tests run against a test DSM only**, never a production NAS, one package at a time
   (`go test -p 1`, as the `task test-acc*` targets do). Write tests create only `tfacc-` objects;
   `SYNOLOGY_ACC_WRITE_PREFIX` makes the provider refuse any other write.
3. **Secrets stay in the environment.** The DSM password comes from `SYNOLOGY_PASSWORD` or
   `SYNOLOGY_PASSWORD_FILE`; never write it to a file in the repository, a URL, a log or a
   diagnostic.
4. **Layers only point down:** `dsm/<family>` and `kit` both sit on `client` and do not know each
   other; `service/<family>` uses both, and `provider` sits on top.
   `.golangci.yml` (depguard) enforces it.
5. **Pinned fixtures come from DSM.** `internal/dsm/testdata/<version>/` is written by a recording
   run (`task test-acc-record`, then `task fixtures:pin`). Never edit one to make a test pass:
   change the fake or the scenario. Before committing a recording, remove any key that names the
   test DSM, its accounts or its shared folders.
6. **`docs/` is generated** by `task docs` from the schema, `templates/` and `examples/`. Edit those,
   not the pages. It is also the users' only list of types: never write a count of types, or a list
   of every type with some property, in `README.md` or `templates/`. What one type does goes in its
   schema descriptions; what every resource shares goes in `templates/index.md.tmpl`, phrased so it
   holds for every type. The family table in `design/architecture.md` is the one other list.
   ([why](DEVELOPMENT.md#documentation))
7. Never commit `bin/`, `.shapes/`, `dist/`, `.terraform.lock.hcl` or state.
8. **Every merge to `main` that touches Go code, `go.mod`/`go.sum`, `docs/`, the registry manifest
   or `.goreleaser.yml` is a release**, signed and published to the Terraform Registry by
   `.github/workflows/pipeline.yaml`. The commit subject picks the version: `feat:` a minor, anything
   else a patch; while below 1.0 a break (`<type>!:` or a `BREAKING CHANGE:` footer) bumps the minor,
   and a major only comes from `+semver: major`. Mark every break: unmarked, it ships as a patch to
   consumers pinned `~> 0.N.0`. ([why](DEVELOPMENT.md#versions))
9. **What users' state holds is a contract once released**: schemas, resource identities, import IDs
   and private state (the NAS binding's digest included). Change one only with a state upgrade or a
   marked break.
10. **Never create, move or delete a `v*` tag, or edit a published release, by hand.** The pipeline
    tags; a published version's checksums sit in consumers' lock files. Fix a bad release with the
    next one.
11. **`GitVersion.yaml` and `cliff.toml` must recognise the same breaking markers** with the same
    `(?im)` anchoring, or the version and the notes describe different releases.

## Before a change is done

```powershell
task fmt
task lint
task test
task docs:check
terraform fmt -check -recursive examples
bash .github/scripts/scan-diff.sh <last release tag>
```

A change to the client, a family, a method or the fake also needs `task test-acc-write` on a test
DSM, and a new recording and pin when DSM's replies differ from the pinned shapes.

## Commits

Conventional Commits, scoped to the family or layer changed: `feat(share): …`, `fix(client): …`,
`test(dsmfake): …`, `docs: …`. The subject decides the release (rule 8); mark a breaking change
`<type>!:` or with a `BREAKING CHANGE:` footer.
