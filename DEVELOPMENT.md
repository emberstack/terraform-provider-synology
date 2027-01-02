# Development

This guide is for working on the provider. [README.md](README.md) introduces it, the generated
[docs/](docs/) are its user reference, and [design/architecture.md](design/architecture.md)
describes its design.

## Requirements

| Tool | Version | Needed for |
|---|---|---|
| Go | 1.27.4 or later (the `go` line in `go.mod`) | Building and testing. `tfplugindocs` is a Go tool of the module (`go tool tfplugindocs`) and needs no separate install. |
| Terraform | 1.12 or later, on `PATH`; 1.14 or later for the action tests | Tests and `task docs`. The provider itself works with 1.11 or later, but the tests import resources with `identity` blocks, which need 1.12. Actions need 1.14; below it, the action tests skip. |
| [Task](https://taskfile.dev) | 3 | Optional. Every task runs plain `go`, `terraform`, `git` or `golangci-lint` commands, which you can also run directly. |
| golangci-lint | v2 | `task lint`, which vets and lints for this platform and for Linux, and vets for linux/386. `.golangci.yml` uses the v2 format. |
| Git | any | `task docs:check`. |
| [GoReleaser](https://goreleaser.com) | v2 | Optional. `task release:snapshot` builds the release archives locally; CI does the same on every run (see [Releases](#releases)). |

The tests use the `terraform` on `PATH`, or the one `TF_ACC_TERRAFORM_PATH` names; `task docs` uses
the one on `PATH`. Without one, both download the latest Terraform release, which needs network
access. The [CLI tests](#offline-tests), which `task test` includes, start plain `terraform` and fail
without one on `PATH`.

## Repository layout

| Path | Holds |
|---|---|
| `main.go` | The entry point. It serves the provider at its source address and handles `-debug`. |
| `internal/client` | The wire protocol: TLS, sign-in and session, password confirmation, the API list, request encoding, the error model, the write guard, upload and download, and the reply-shape recorder. It knows no API family. |
| `internal/dsm` | What the families share: lenient reading of reply objects (`Object`), checked reading of list replies (`DecodeList`, `DecodeArray`, `DecodeKeyed`), in-process write locks (`Serialize`), and locks that also hold across provider processes (`SerializeAcross`, `LockFile`). |
| `internal/dsm/<family>` | One package per DSM API family: `accountpolicy`, `acl`, `appportal`, `apppriv`, `certificate`, `configbackup`, `container`, `ddns`, `delegation`, `fileservice`, `filestation`, `group`, `indexing`, `iscsi`, `network`, `nfsprivilege`, `notification`, `pkgcenter`, `power`, `quota`, `region`, `resourcemonitor`, `security`, `share`, `snmp`, `speedlimit`, `storage`, `support`, `surveillancestation`, `systeminfo`, `task`, `terminal`, `universalsearch`, `upgrade`, `user`, `webdsm`. [design/architecture.md](design/architecture.md#overview) maps each to its types. |
| `internal/dsm/dsmtest` | Contract-test support: `FakeClient`, `CheckShapes` and the pinned DSM `Version`. |
| `internal/dsm/testdata/7.4.1-90080u2` | Reply shapes recorded from DSM 7.4.1-90080 Update 2 and pinned. |
| `internal/iso` | Builds deterministic ISO 9660 images with a Joliet volume, in memory, for the File Station image resources. |
| `internal/kit` | Terraform machinery the services share: provider data, the `Family` each service registers, read-back (`Settle`, `Converge`), the settings-resource helpers, diagnostics from errors, `Problem` errors, private-state markers and shared messages. |
| `internal/service/<family>` | Resources, data sources and actions: one package per family above, plus `apiinfo`, which reads the client's API list. Two packages are no family: `internal/service/settingsgroup`, the engine simple settings resources are built on, and `internal/service/principal`, what the resources that belong to a user or group share. |
| `internal/provider` | The provider schema, `ValidateConfig`, `Configure` from the block and the environment, registration, and the source address (`Address`, in `address.go`). |
| `internal/testing/dsmfake` | The fake DSM. |
| `internal/testing/acctest` | The shared test harness: provider factories, configuration helpers, the Terraform CLI runner, acceptance pre-checks, sweeps and settings snapshots. |
| `tools/pinfixtures` | The command that checks recorded reply shapes and pins them. |
| `examples/` | Configurations that `task docs` puts into the documentation. |
| `templates/` | Documentation templates; `index.md.tmpl` is the provider page. |
| `docs/` | Generated documentation. |
| `design/` | `architecture.md`, the design. |
| `.github/` | The CI and release pipeline (`workflows/pipeline.yaml`), the Renovate and housekeeping workflows, `scripts/scan-diff.sh`, which looks for real IPv4 and e-mail addresses in a change, and the issue and pull request templates. |
| `.goreleaser.yml`, `GitVersion.yaml`, `cliff.toml` | The release build, the version rules and the release notes (see [Releases](#releases)). |
| `terraform-registry-manifest.json` | The registry manifest: the plugin protocol (6.0). Each release ships it as `terraform-provider-synology_<version>_manifest.json`. |
| `renovate.json` | Dependency updates: Go modules, workflow actions and the tool versions CI pins. |
| `bin/`, `.shapes/`, `dist/` | Build output, reply-shape recordings and release archives. Git ignores all three. |

### Layers

Packages import downwards only: `dsm` and `kit` both sit on `client` and do not know each other,
`service` uses both, and `provider` sits on top. depguard in `.golangci.yml` enforces the rules below
in non-test code; tests may cross layers.

| Package | Must not import |
|---|---|
| `internal/client` | Any other package of the provider, or the plugin framework. |
| `internal/dsm/...` (not `dsmtest`) | `kit`, `service`, `provider`, or the plugin framework. |
| `internal/kit` | `dsm`, `service` or `provider`. It uses `client` only. |
| `internal/service/...` | `provider`, or another service package except `settingsgroup` and `principal`. |
| Everything but tests, `internal/testing` and `tools` | `internal/testing`, `internal/dsm/dsmtest` or the Terraform test framework. |
| `internal/iso` | Any other package of the provider, or the plugin framework. |

### Conventions

- A family package is named after its API family. It holds `methods.go` (the `Method` descriptors,
  the `Code…` constants with their meanings, and the `Methods` list) and `<family>.go` (the model and
  reads). Writes go in `write.go` once there are more than a few, otherwise in `<family>.go`. Larger
  families split further by object, such as `share` (`permission.go`, `snapshot.go`, `recyclebin.go`,
  `report.go`). Package Center's family is `pkgcenter`, since `package` is a Go keyword.
  `TestMethodDescriptors` in `internal/dsm` checks every family's `Methods`, and lists the families.
- A model field DSM may leave out is a pointer; nil means DSM did not return it.
- The user, group and shared-folder lists, from which the provider decides absence, are read with
  `dsm.DecodeList`, which refuses a list whose length differs from its `total`.
- A service package holds one file per type, `resource_<type>.go`, `data_source_<type>.go` or
  `action_<name>.go`, where `<type>` is the Terraform type without `synology_`. Offline tests go in
  `<same name>_test.go`, acceptance tests in `*_acc_test.go`. Constructors are named
  `New<Type>Resource`, `New<Type>DataSource` and `New<Type>Action`, such as
  `NewFileStationFolderResource` and `NewGroupsDataSource`; `TestConstructorsLiveInTheirOwnFiles` in
  `internal/provider` holds them to their files.
- Service code imports a family under the alias `dsm<family>`, such as `dsmgroup`.
- Go names carry the type in camel case, with initialisms as Go writes them: `<camelType>Resource`,
  `<camelType>ResourceModel`, `<camelType>DataSource`, `<camelType>DataSourceModel`,
  `<camelType>IdentityModel`, and `New<CamelType>Resource` (`apiInfoDataSource`,
  `NewAPIInfoDataSource`). Descriptors are `Method<Name>` and codes `Code<Meaning>`
  (`MethodPermissionSet`, `CodeNotFound`). Tests are `Test<CamelType><Behaviour>`,
  `TestAcc<CamelType>`, `Test<Family>Contract` and `TestAcc<Family>Contract`.
- Every resource has a resource identity and supports import. A string attribute whose name
  contains `passw`, `secret`, `otp`, `token` or `private` is write-only and sensitive; a Bool or
  Int64, such as its `_wo_version`, may have such a name, because it cannot hold a secret. An
  attribute is write-only exactly when its name ends in `_wo`. An action takes no such string. Every
  type is `synology_<snake_case>`. The provider block takes no credential. `TestSchemas` in
  `internal/provider` enforces these rules.
- New attributes use these names: a switch is `enabled` or `<thing>_enabled`; a moment is
  `<thing>_at`, in RFC 3339; a time of day is `start_time`; a time zone is `time_zone`. A settings
  group's name, its import ID, is its type's name without `synology_` and the family's prefix.
  Attributes released under another name keep it: `releasedNames` in
  `internal/provider/provider_test.go` lists them, and nothing is added there.
- `ValidateConfig` never decides on a value that is not known yet (`kit.Known`); the plan or the
  apply checks it again. Simple rules are validators (`kit.OneOf`, `kit.Between`,
  `kit.LengthBetween`).
- Look in `internal/kit` and `internal/dsm` before writing a helper: conversions between pointers and
  framework values, comparing a configured value with DSM's (`kit.Differs`), deciding when a
  write-only secret is due (`kit.SecretRotates`, `kit.SecretMissing`, `kit.CheckSecretVersion`),
  checking a host name (`kit.HostName`), and DSM's day lists (`dsm.ParseDays`, `dsm.FormatDays`).
- A read-back waits for DSM to show a write for at most a budget. A service package's resources use
  its `readBackBudget` constant; resources built on `internal/service/settingsgroup` use their
  `Def`'s `Budget`, or the engine's own (30 s) when it sets none. Longer work has budgets of its own,
  such as `serviceBudget` in `fileservice` or `buildingBudget` in `container`. A read-back takes its
  budget through `kit.ProviderData.Budget`, which returns the tests' override
  (`provider.WithReadBackBudget`) instead when one is set.
- Errors reach diagnostics through `kit.AddError`, `kit.AddAttributeError` and `kit.AddWarning`. A
  message is shown only when it is known to be free of secrets: the client's error types,
  `kit.Problem`, and types with a `SafeError()` method. Any other error is shown by its type only.
- Tests live in external packages (`<package>_test`), unless they need unexported code, as
  `internal_test.go` in `client` does. Every object an acceptance test creates is named `tfacc-…`.
- Imports are grouped: standard library, third party, then this module (goimports with the module as
  local prefix).

## Build and use a local build

`task build` builds `bin/terraform-provider-synology` (with `.exe` on Windows).

To use it from a Terraform configuration, point a
[`dev_overrides`](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers)
entry at `bin/`. Terraform expands environment variables in the path, so the CLI configuration file
can be committed in the consuming repository and stay machine-independent:

```hcl
provider_installation {
  dev_overrides {
    "registry.terraform.io/emberstack/synology" = "${TERRAFORM_PROVIDER_SYNOLOGY}/bin"
  }
  direct {}
}
```

Set `TF_CLI_CONFIG_FILE` to that file and `TERRAFORM_PROVIDER_SYNOLOGY` to your checkout of this
repository. The key is the provider's full source address, `Address` in
`internal/provider/address.go`; a configuration's `source = "emberstack/synology"` resolves to it.
Terraform then loads the provider from `bin/`,
so nothing has to be published. Every command prints a "Provider development overrides are in
effect" warning, and version constraints for this provider are ignored. Run `task build` again after
each change.

To debug, start the provider with `-debug`, for example `go run . -debug`, or under Delve with
`dlv debug . -- -debug`. It prints a `TF_REATTACH_PROVIDERS` value; set it in the shell where you
run Terraform. Terraform then uses the running provider instead of starting one. The provider reads
its `SYNOLOGY_*` variables from the environment it was started in, not from Terraform's.

With `TF_LOG=DEBUG` (or `TF_LOG_PROVIDER=DEBUG`), the provider logs one line per request to DSM: the
API, method and version, the attempt, the HTTP status or the kind of failure, the duration and the
reply's size. It never logs a parameter, a header or a reply.

## Offline tests

`task test` builds the provider into `bin/` and runs every offline test: `go test ./... -count=1`,
with `TF_ACC` cleared so that no acceptance test runs, and `SYNOLOGY_TEST_PROVIDER_DIR` set for the
CLI tests below. `task test-race` runs the packages that hold what parallel resources share
under the race detector; it needs cgo and a C compiler. The offline tests cover:

- `internal/client`: the wire protocol, TLS (CA files and certificate pins, against the fake's
  certificate), sessions, encoding, error meanings and the write guard.
- `internal/dsm`: the decoders, and the locks, including two processes contending for one lock file
  (the test binary starts itself as the second process).
- `internal/dsm/<family>`: unit tests and the offline contract scenarios (see
  [Contract tests and fixtures](#contract-tests-and-fixtures)).
- `internal/provider`: schemas, configuration validation, password sources and sign-in errors, and
  the shared machinery run through Terraform with a test-only family (`provider.WithFamily`, in
  `export_test.go`): a settings resource built from the kit's helpers, and an action triggered by
  a `terraform_data` resource's `lifecycle { action_trigger { ... } }`. It also runs
  `terraform validate` over every folder of `examples/`, for which the test binary serves the
  provider, and compares the family table in `design/architecture.md` with the registered types.
- `internal/service/<family>`: real Terraform runs (plan, apply, import and destroy) through the
  plugin testing framework, against the fake DSM.

They need no DSM and no network: the fake DSM listens on the loopback interface. Most tests call
`t.Parallel()`, and packages run in parallel. The provider under test reads its environment from a
map the test passes (`provider.WithEnv`, through `acctest.Factories`), so tests do not share the
process environment, and `SYNOLOGY_*` variables in your shell do not reach them. The whole suite
takes about two minutes.

One test runs the real Terraform CLI instead, in a fresh folder, against the fake DSM and a built
provider loaded through `dev_overrides`: `TestFileStationSharingLinkIDInCLIOutput`. `task test` runs
it; a plain `go test` skips it unless `SYNOLOGY_TEST_PROVIDER_DIR` names a folder holding a build
of this copy (`task build` puts one in `bin/`):

```sh
task build
SYNOLOGY_TEST_PROVIDER_DIR="$PWD/bin" go test ./internal/service/filestation -count=1 -run CLI
```

CI builds the provider and sets `SYNOLOGY_TEST_PROVIDER_DIR`, so it runs there on every change. A
test starts the CLI with `acctest.TerraformCLI`.

Run one package, or one test:

```sh
go test ./internal/service/group -count=1
go test ./internal/service/group -count=1 -run '^TestGroupLifecycle$' -v
```

Do not run `go test ./...` itself in a shell where `TF_ACC` and `SYNOLOGY_ENDPOINT` are set: it then
runs the acceptance tests as well, without `-p 1`.

### The fake DSM

`dsmfake.New(t)` starts a strict, in-process DSM over TLS with a self-signed certificate. It holds
its objects in memory, starts with DSM's built-in users (`admin`, `guest`) and groups
(`administrators`, `http`, `users`), and answers with the replies and codes DSM gives; the contract
tests hold it to the pinned shapes. It fails the test on anything the provider must never send: a
method other than POST, a query string, a body that is neither a form nor a multipart upload, a call
without the session id in the body or without the `X-SYNO-TOKEN` header, a multipart upload to an
API no family takes uploads for, a File Station upload without the session cookie, with a part after
the file or with a file part not named `file`, a sign-in other than Auth v7, a password confirmation
without the password as a JSON string, or a parameter that is not JSON text on a JSON-format API.
Family fakes add checks of their own: the File Station fake fails the test on `CopyMove.start` with
`overwrite`, `Sharing.list` with `filter_type`, `Delete.start` without `recursive` and `mount_iso`
without `user_set`; the identity fakes on `set_all_mustchgpwd`, on a negative speed limit and on an
unknown key of a password policy; the Task Scheduler fake on a create, or a `.Root` write, of a
monthly schedule that names no week; the iSCSI fake on a request DSM's answer to which was never
recorded, such as a target create with CHAP and no password; the SNMP fake on an unknown key; the Package Center fake
on a settings write of any key but `enable_dsm` and the three auto-update keys, or of only some of
those three; and the DSM Update fake on any call to the APIs that check for, download, install or
cancel an update. The power fake fails the test on a fan or LED write to a DSM without fans or
adjustable LEDs, a fan mode the model does not offer, a brightness outside its range, and a
brightness write that does not send the schedule back unchanged. A check of something DSM would
take, but the provider never sends by choice, fails through `f.neverSent`; when the provider starts
to offer it, remove the check. A broken protocol rule fails through `f.t.Errorf`. Uploads are routed
to the family of their API (a family file registers its upload handler with `registerUpload`). It
answers an unknown API with code 102, a method it does not implement with 103, and an unsupported
version with 104. Its sign-in needs the password the user table holds for the account, or `Password`.

An error the fake answers with must be one DSM was recorded giving to that method: the fake fails the
test otherwise (`recorded.go`). Record the error with a contract step, or do not answer it. Errors a
test injects with the helpers below are not checked, and `unrecorded` lists the few exceptions with
their reasons; it may only shrink.

Tests point Terraform at it with `acctest.FakeFactories(f)` and `acctest.FakeConfig(f, body)`, and
change it between steps, usually in a step's `PreConfig`. `apiMethod` is the API and method joined
with a dot, such as `SYNO.Core.Share.list`.

| Helper | Effect |
|---|---|
| `FailOnce(apiMethod, code)` | The next request fails with `code`. Each call queues one more failure. A session code (106, 107, 119) also ends the session. |
| `FailAfterOnce(apiMethod, code)` | The next request does its work, then reports `code`. |
| `LoseReplyOnce(apiMethod)` | The next request does its work, then the connection closes without an answer, as when the reply is lost. |
| `IgnoreOnce(apiMethod)` | The next request answers success and changes nothing. |
| `SetLoginCode(code)`, `SetRedirect(url)` | Every sign-in fails with this code; every request is answered with a 307 to this URL. |
| `SetAPI(name, api)`, `AddAPI(name, api, handler)` | Changes what the API list says of an API; adds an API only this test uses, for a client feature no family uses yet. |
| `Confirmed(request)` | Whether a request carries a password-confirmation token its session was issued, using it up. A handler of a write that needs one calls it. |
| `Calls`, `LastKeys`, `Logins`, `Logouts` | Count requests, and give the parameter names of the latest one. |
| `CheckSerialAlarmRuleWrites`, `CheckSerialStorageWrites`, `CheckSerialISCSIWrites` | Check the provider's locks, on request: each holds every write of its group for a while and fails the test when a call the lock should keep out arrives meanwhile. |

Every family's file adds helpers that seed, change and read its objects the way someone working in
DSM would, such as `RemoveShare`, `ReplaceUser`, `SetACL` or `CurrentDefaultCertificate`;
`go doc -all ./internal/testing/dsmfake` lists them with what each does. Helpers about a secret,
such as `UserPassword`, compare it and never return it. The fake answers as a virtual DSM on the
tested release, with nothing but what each file says it starts with. To change it between a plan and
its apply, use the plan check `acctest.BetweenPlanAndApply`.

`acctest.CheckedEnv` is `acctest.FakeEnv` for a test that also compares the fake's replies with the
pinned shapes. `acctest.CheckGone` is a `CheckDestroy` for acceptance tests that reads DSM.

`acctest.Factories` shortens every resource's read-back budget to one second
(`provider.WithReadBackBudget`). A write the fake acknowledges but never applies (`IgnoreOnce`)
therefore fails in a second instead of 30 or 60.

## A test DSM

Acceptance tests need a DSM of their own: a physical test NAS, or Virtual DSM, which is DSM running
as a virtual machine (for example in Synology Virtual Machine Manager, or another hypervisor that
runs Virtual DSM). Never point write tests at a production DSM: they create, change and delete
users, groups, shared folders and much else, and change settings DSM keeps once.

The test DSM needs:

- DSM 7.4.1. The pinned fixtures come from 7.4.1-90080 Update 2.
- A storage pool and a Btrfs volume, `/volume1`.
- At least one shared folder on that volume, created in DSM. Write tests create shared folders only
  on a volume that already has one, so a mistyped volume fails the test instead.
- An account in the `administrators` group, without 2-factor authentication, used only for tests.
  Its name must not start with `tfacc-`: the sweeps delete every `tfacc-` user.
- HTTPS on port 5001, DSM's default. A self-signed certificate is fine: set
  `SYNOLOGY_INSECURE_SKIP_VERIFY=true`, set `SYNOLOGY_CA_FILE` to a PEM file with DSM's certificate
  or the CA that signed it, or pin its public key with `SYNOLOGY_TLS_SPKI_SHA256`. With
  `SYNOLOGY_CA_FILE`, the certificate must name the host in `SYNOLOGY_ENDPOINT`. `TestAccTLSPin`
  pins whatever certificate DSM presents, reading it with verification off first, and needs no pin
  in the environment; it overrides `SYNOLOGY_INSECURE_SKIP_VERIFY` in its provider block.
- A name for its address in the hosts file (`/etc/hosts`, or `C:\Windows\System32\drivers\etc\hosts`
  on Windows), such as `<address> dsm.test`. The endpoint is then `https://dsm.test:5001`.
- When `HTTPS_PROXY` is set, a `NO_PROXY` that covers that name, such as `NO_PROXY=dsm.test`. The
  provider honours both.
- Internet access: the package tests install PDF Viewer from Synology's catalogue, which
  `TestAccPackageDataSources` reads too, and the container tests pull from Docker Hub.

Container Manager must be installed for the container tests (`internal/dsm/container`,
`internal/service/container`). The project tests pull `alpine:3.20` and build a macvlan network on
`eth0` in the documentation range 192.0.2.0/24. The other container tests create Docker networks in
198.51.100.0/24 and 203.0.113.0/24 (and 2001:db8:1::/64) and registry entries for
`registry.example.com`; `TestAccContainerImage` and `TestAccContainerDockerContract` pull
`busybox:1.36.1` and delete it afterwards, and no other test may use busybox. The Universal Search
tests need the Universal Search package. The iSCSI tests need SAN Manager's iSCSI service, present
on DSM 7.4.1 by default; they create thin LUNs of 1 GiB, one of which grows to 2 GiB, on
`SYNOLOGY_ACC_SHARE_VOLUME`, and targets that listen on TCP 3260 while they exist. The sweeps
tolerate a DSM without Container Manager. The Surveillance Station tests (`internal/dsm/surveillancestation`,
`internal/service/surveillancestation`) need the Surveillance Station package and a free camera licence:
a virtual DSM comes with none, and the tests skip there, naming the licence. They create cameras
on documentation addresses (192.0.2.0/24), which no camera answers on, of the models
`HIKVISION DS-2CD2043G0-I` and `D-Link DCS-4602EV`, which Surveillance Station's device pack must
have, and time lapse tasks of those cameras, which make no video, and delete both with their folders. The notification filters tests need only the package: they are
settings tests, which change which events send a push notification and put the filters back.

Tests that find the test DSM in another state skip or fail before writing. It should have:

- SNMP off, with no SNMPv3 user and no community; the SNMP tests skip otherwise, except when the
  SNMPv3 user carries the test prefix: that is a killed run's own leftover, which the test removes
  first, turning SNMP off. The system name, location and contact that run left are kept as found.
- FTP off: the identity tests write application privileges and speed limits for FTP only, and never
  touch `SYNO.Desktop` or File Station limits. The `everyone` rule of FTP is written, and restored,
  only when `SYNOLOGY_ACC_WRITE_ALLOW` holds `everyone_app=SYNO.FTP`.
- Mail notifications without OAuth and without SMTP authentication, time kept by NTP, all support
  switches off, and no non-default indexed media folders. The mail test skips on a DSM with SMTP
  authentication configured, whose password it could not put back, except when the SMTP account
  carries the test prefix: that is a killed run's own leftover, and the test first turns
  authentication off with no account (the only state a run starts from) before taking its snapshot.
  The leftover's other mail settings (server, port, sender, subject prefix) cannot be recovered and
  are restored as found.
- Document Viewer not installed: it conflicts with PDF Viewer, and the package tests skip while it
  is.
- Package Center's auto-update policy set to anything but *Customize package update policy*: the
  Package Center settings tests skip on that one, because it was never recorded whether the
  per-package choices outlive a change of the policy.
- ISO mounts allowed (File Station > Settings > Mount, on by default).
- Password strength rules that the tests' passwords pass: 36 characters with upper and lower case,
  a digit and a special character, without the user name.

A write run changes the test DSM. The settings tests restore what they change, except where noted:

- The settings tests change the file services, Package Center's desktop notifications and
  auto-update policy (the contract sets each policy for a moment, *all packages to the latest
  versions* included), File
  Station's login-portal alias and the portal's title bar, DSM's external access address, the
  password strength rules, FTP's speed-limit switch, the time zone, the SSH service, Auto Block,
  Account Protection, DoS protection, Security Advisor, SNMP, DSM's update policy and schedule (moved
  from *notify* to *important updates* for one step, never to *latest updates*, with a schedule three
  days ahead), the storage schedules, the fan speed mode and LED brightness (on a test NAS that
  has them; a virtual DSM has neither, and the test checks that the provider refuses both there)
  and the system settings, and restore each group when they end.
  The external access tests
  (`TestAccWebDSMContract`, `TestAccWebDSMExternalAccess`) skip their writes on a DSM whose external
  access host name is set to a name without the write prefix, because the write guard would refuse to
  put that name back: the contract test makes its reads first, the other skips before its Terraform
  steps. An empty host name is restored, so those tests run. The FTP test turns FTP
  on, on port 2121; the FTP security test turns anonymous FTP on; Auto Block and Account Protection
  are on for one step each; DoS protection is turned on only for the `pppoe` interface, which a
  virtual DSM has but does not use; the scrubbing test starts its schedule next February, so no scrub
  runs; the mail tests point DSM at `192.0.2.25:2525` and never send mail; webhook tests pass every
  URL through `acctest.CheckWebhookURL`, which admits only http or https URLs whose host ends in
  `.invalid` (such as `example.invalid`) or is a documentation address (192.0.2.0/24,
  198.51.100.0/24, 203.0.113.0/24, 2001:db8::/32). `TestAccTime` changes the time zone: never run it
  beside the task tests.
- The terminal tests turn SSH on, move its port and turn Telnet on, and put all three back. No other
  test changes the SSH, SFTP or rsync-over-SSH port or turns Telnet on; the file-service tests
  check that SSH's port and enable flag stay as they were.
- Not restored, because DSM cannot clear them: the SMB veto file list (the SMB test leaves
  `/*.tfacc/` in it, with veto files off, on a DSM that had none), the FTP external address, and the
  TFTP root folder, which DSM clears itself when the test's shared folder is swept.
- The package tests install, start, stop and uninstall PDF Viewer.
- `TestAccShareActions` writes a permission report into a `tfacc-` shared folder; DSM remembers that
  folder as the last report location, which its next report dialog offers.
- The task tests create disabled `tfacc-` tasks whose scripts exit at once (`true`, `exit 0`, and
  `exit 3` where a failure is the point), and a boot-up and a shutdown task whose events are never
  fired; the test DSM is never rebooted. Root-owned tasks confirm the test account's password with
  DSM, so it must be the one in `SYNOLOGY_PASSWORD`, as for every test.
- The certificate tests import `tfacc-` certificates generated in the test (RSA 2048, never stored;
  `acctest.NewTestCertificate`, and `acctest.NewTestChain` for one signed by a test CA; the ECDSA
  ones of `acctest.NewTestCertificateECDSA` are used offline only), and the login-portal tests
  create `tfacc-<token>.example.com` reverse proxy rules on port 443, which share DSM's listener,
  and `tfacc-` access control profiles.
- The Auto Block tests use documentation addresses only (the write guard refuses any other).

DSM's Auto Block and Account Protection count failed sign-ins. The suite never signs in with a
wrong password, but a wrong `SYNOLOGY_PASSWORD` fails every test with at least one failed sign-in
each. Check the connection with one read-only test first (see below).

## Acceptance tests

Acceptance tests are the `TestAcc*` tests. They run against the DSM the process environment names,
most through Terraform and the contract tests through the client directly, and run only when
`TF_ACC` is set.

| Variable | Value |
|---|---|
| `SYNOLOGY_ENDPOINT` | The test DSM, such as `https://dsm.test:5001`. Without it, every acceptance test skips. |
| `SYNOLOGY_USERNAME` | The test account. |
| `SYNOLOGY_PASSWORD` or `SYNOLOGY_PASSWORD_FILE` | Its password, or a file holding it. Set one. |
| `SYNOLOGY_INSECURE_SKIP_VERIFY`, `SYNOLOGY_CA_FILE` or `SYNOLOGY_TLS_SPKI_SHA256` | `true`, a PEM file, or pins, for a self-signed certificate. |
| `TF_ACC` | Any non-empty value runs acceptance tests. The `test-acc` tasks set `1`. |
| `SYNOLOGY_ACC_WRITE` | `1` runs write tests; without it they skip. |
| `SYNOLOGY_ACC_WRITE_PREFIX` | Must be `tfacc-` for write tests, which fail otherwise. The provider then refuses any write to an object whose name lacks the prefix, before sending it. Set but empty, it is an error. |
| `SYNOLOGY_ACC_WRITE_SETTINGS` | `1` runs settings tests, which change setting groups DSM keeps once (a file service, Auto Block) and restore them afterwards; the guard then admits settings writes. Without it they skip. Set it only on a test DSM whose settings may change for the length of a run. |
| `SYNOLOGY_ACC_WRITE_ALLOW` | Objects tests may write although their names cannot carry the prefix, by class. The full suite needs `image=busybox;package=PDFViewer;everyone_app=SYNO.FTP;default_certificate=<id>`: the image tests pull and delete `busybox:1.36.1`, the package tests install and uninstall PDF Viewer, one test changes FTP's `everyone` rule, and the `TestAccCertificateDefault*` tests make a certificate of their own the default for a moment. The id is that of DSM's default certificate, which they make the default again; run without it, they skip and name it. Without its entry, a test skips. For the guard, an entry also admits a tag (`busybox` admits `busybox:1.36`); the tests look for the bare name. Never list a package other tests need, such as Container Manager. |
| `SYNOLOGY_ACC_SHARE_VOLUME` | The volume write tests create shared folders on. Defaults to `/volume1`. |
| `SYNOLOGY_RECORD_SHAPES` | A directory that receives the shape of every DSM reply (see [Recording and pinning](#recording-and-pinning)). |

`SYNOLOGY_TIMEOUT` works as it does for the provider. `go test` runs each package in its own
directory, so give `SYNOLOGY_PASSWORD_FILE`, `SYNOLOGY_CA_FILE` and `SYNOLOGY_RECORD_SHAPES` as
absolute paths.

### Read-only and write runs

| Task | Runs |
|---|---|
| `task test-acc` | Read-only: the tests whose only pre-check is `acctest.PreCheck` read DSM and change nothing. Every other acceptance test is a write test and skips, also in a shell that sets `SYNOLOGY_ACC_WRITE`. |
| `task test-acc-write` | Every acceptance test. It sets `SYNOLOGY_ACC_WRITE=1` and `SYNOLOGY_ACC_WRITE_PREFIX=tfacc-`. |
| `task test-acc-record` | As `test-acc-write`, and records reply shapes into `SHAPES`. |

Each runs `go test -p 1 ./... -count=1 -run '<RUN>' -timeout 60m -v`, where `RUN` defaults to
`^TestAcc[A-Z]`, every acceptance test. `-run` takes an unanchored regular expression, so
`RUN=TestAccGroup` also runs `TestAccGroupContract`; anchor it to run one test:

```sh
task test-acc-write RUN='^TestAccGroup$'
```

Without Task, set the variables and run the same command, for example
`go test -p 1 ./internal/service/group -count=1 -run '^TestAccGroup$' -v`.

### The guard and the sweeps

Write tests touch only objects they create:

- Every object is named `tfacc-<token>…`, where the token is eight random hex characters per test.
- The provider under test and the tests' own client refuse, before sending, any write whose
  descriptor's checks do not all pass (see [The write guard](#the-write-guard)): every name it
  carries starts with `tfacc-`, every path lies in a `tfacc-` shared folder, every id was read on a
  `tfacc-` object, every image or package, and every application whose `everyone` rule is written,
  is in `SYNOLOGY_ACC_WRITE_ALLOW`, and every address is in a documentation range. The machine that
  runs the tests must not reach DSM from such a range: the tests block those addresses.
- One write reaches an object DSM had before the tests: `acctest.RestoreDefaultCertificate` makes the
  certificate in the class `default_certificate` the default again. No other write admits it.
- `acctest.Setup` sweeps the kinds of object the test creates before and after the test, also when it
  fails: it deletes every one whose name starts with `tfacc-`, and reads DSM back for up to 15 s to
  confirm each is gone. The kinds are `Users`, `Groups`, `Shares`, `ContainerProjects`,
  `ContainerNetworks`, `ContainerRegistries`, `Certificates`, `ReverseProxyRules`,
  `AccessControlProfiles`, `ISCSILUNs`, `ISCSITargets`, `ScheduledTasks`, `TriggeredTasks`,
  `RsyncAccounts`, `SharingLinks`, `ISOMounts`, `NotificationWebhooks`, `NotificationTemplates`,
  `UniversalSearchFolders`, `ResourceMonitorAlarms`, `SmartTestTasks`, `SurveillanceStationCameras` and
  `SurveillanceStationTimeLapses`. A kind's `Before` kinds are swept first,
  whatever the test asked for: container projects before shared folders and Docker networks, time lapse tasks before cameras (deleting a
  camera deletes none of its tasks) (a
  network sweep disconnects only `tfacc-` containers, and reports a network that has others),
  reverse proxy rules before certificates and access control profiles (the
  certificate sweep never deletes the default, and moves any remaining service to it first), and
  iSCSI targets before LUNs. Other orders are the test's: pass `RsyncAccounts` before `Users`, and
  `SharingLinks` (swept by shared path, since links outlive their shared folder, marked broken) and
  `ISOMounts` (by mount point) before `Shares`. Folders and files live inside `tfacc-` shared folders
  and go with them.
- Objects that cannot carry the prefix are cleaned by their tests: `acctest.ImageCleanup` removes an
  allow-listed image before and after a test (call it before `acctest.Setup`, so its cleanup runs
  after the sweeps), `acctest.SetupPackage` uninstalls a PDF Viewer an interrupted run left, before
  and after the test, and `acctest.ClearAutoBlockEntries` removes the Auto Block test addresses. DSM
  deletes the images a project's containers used when it deletes the project, so `alpine:3.20`
  usually goes with the project sweep, and it drops a deleted user's or group's application rules,
  delegated roles, speed limits and rsync account, so they go with the user and group sweeps.
  Resource Monitor alarm rules have no name: the tests give their rules one of the thresholds in
  `acctest.AlarmMarkers`, by which the `ResourceMonitorAlarms` sweep finds a rule a killed run left.
- After the test, it reports any object that carries the test's token without the prefix, and signs
  out every session the test opened.

Packages must run one at a time (`go test -p 1`): they share one DSM and sweep each other's
`tfacc-` objects. For the same reason, never run two acceptance runs against one DSM at once, and
never create objects named `tfacc-…` on the test DSM by hand.

Leftovers from an interrupted run are deleted by the next write run's sweeps. When a sweep cannot
delete one, the test fails and names it; delete it in DSM (such as Control Panel > User & Group, or
Control Panel > Shared Folder) and run again. Objects reported as carrying a test's token without the
prefix must also be deleted by hand: the guard does not let the suite delete them.

`TestAccUser` proves that DSM stores the password the provider sent by signing in as the `tfacc-`
user it created. DSM checks the password first: a wrong one gets code 400, and a right one gets a
session, or code 402 for an account that may not sign in, such as a new user without administrator
rights. A session and 402 therefore both prove the password. The test never signs in with a wrong
password.

DSM refuses or loses overlapping writes to local accounts and speed limits, so the identity families
serialise them per client (`dsm.Serialize`). Two Terraform processes against one DSM can still meet
code 3112 on a `synology_user` create: run again. `TestAccQuota` and `TestAccACL` create their
`tfacc-` user and group with the test's own client.

### The write guard

Each write descriptor lists `Checks`, rules that say what a parameter, or values inside it, must be:
a prefixed name, a path in a prefixed shared folder, an id read on a prefixed object, an
allow-listed name or a documentation address. The client refuses a write whose checks do not all
pass, before it sends anything. [design/architecture.md](design/architecture.md#write-guard) has the
rule language and what the guard refuses.

### Settings tests

A test of a settings resource changes the test DSM's own configuration, so it:

1. calls `acctest.PreCheckSettings(t)` first, which skips it unless the write opt-ins and
   `SYNOLOGY_ACC_WRITE_SETTINGS=1` are set, then `acctest.Setup` (or `acctest.Client`);
2. calls `acctest.SettingsSnapshot(t, read, restore)` after `Setup`, with its own client: `read`
   returns the writable settings (not values DSM computes), `restore` sends them back. It reads the
   group before the test, and when the test ends sends the snapshot back and reads until DSM shows
   it, failing the test otherwise. Cleanups run last-in first-out, so the restore runs before the
   sweeps;
3. changes only harmless settings, and never one that could cut the tests' access to the test DSM
   (its HTTPS port, certificate or firewall). Only the Terminal tests touch the SSH service, its port
   or Telnet, and they restore all three.

A test that calls `acctest.PreCheckSettings` is a settings test; one that calls only `acctest.Setup`
is a plain write test, also in a family whose other tests are settings tests, such as `fileservice`.
[A test DSM](#a-test-dsm) lists what the settings tests change. The security, SNMP, Terminal and
Package Center groups are snapshotted by helpers of their own (`acctest.AutoBlockSnapshot`,
`AccountProtectionSnapshot`, `DoSSnapshot`, `AdvisorSnapshot`, `AlertSnapshot`, `SNMPSnapshot`,
`TerminalSnapshot`, `PackageCenterSnapshot`). NFS rules need no settings write: DSM keeps them
whether the NFS service runs or not. The Security Advisor restore writes the baseline only when a
test changed it, because any write of it resets the custom checklist's real-time checks.

### Examples

PowerShell, with the password loaded into the process environment only:

```powershell
$env:SYNOLOGY_ENDPOINT = 'https://dsm.test:5001'
$env:SYNOLOGY_USERNAME = 'terraform'
$env:SYNOLOGY_INSECURE_SKIP_VERIFY = 'true'
# From a secret store, or prompt for it instead:
$env:SYNOLOGY_PASSWORD = Get-Secret -Name '<secret>' -AsPlainText
# $env:SYNOLOGY_PASSWORD = [System.Net.NetworkCredential]::new('', (Read-Host 'DSM password' -AsSecureString)).Password

task test-acc RUN=TestAccDataSources   # check the connection first
task test-acc-write

Remove-Item Env:SYNOLOGY_PASSWORD
```

POSIX shell:

```sh
export SYNOLOGY_ENDPOINT=https://dsm.test:5001
export SYNOLOGY_USERNAME=terraform
export SYNOLOGY_CA_FILE="$HOME/dsm-test/ca.pem"
printf 'DSM password: '; stty -echo; read -r SYNOLOGY_PASSWORD; stty echo; printf '\n'
export SYNOLOGY_PASSWORD

task test-acc RUN=TestAccDataSources   # check the connection first
task test-acc-write

unset SYNOLOGY_PASSWORD
```

## Contract tests and fixtures

Each family package has a contract in `internal/dsm/<family>/contract_test.go`: a scenario that calls
DSM the way the provider does, including the refusals it relies on, such as a duplicate create or a
missing object, and asserts DSM's answers. It runs twice:

- **Offline**, as `Test<Family>Contract`, against the fake DSM through `dsmtest.FakeClient`, which
  records the shape of every reply into a temporary directory. `dsmtest.CheckShapes` then compares
  each recording with the pinned one of the same name in `internal/dsm/testdata/7.4.1-90080u2`.
- **Live**, as `TestAcc<Family>Contract`, against a test DSM. It is a write test. With
  `SYNOLOGY_RECORD_SHAPES` set, the client records the shape of every reply.

`CheckShapes` fails the test when:

- the fake answered in a way DSM was never recorded answering (no pinned file of that name);
- the client sent a request parameter DSM's recording does not have;
- the HTTP status, or a download's headers, differ;
- the fake's reply has a key or a type DSM's reply does not have;
- a pinned recording of the family's APIs was not produced by the scenario.

The comparison runs one way: DSM's recording may have keys the fake leaves out. `SYNO.API.Info`
recordings are not compared. A contract owns the recordings of the API prefixes it passes to
`CheckShapes`; families that share an API name list their own, as the user contract
(`SYNO.Core.User.list.`, `.get.`, `.create.`, `.set.`, `.delete.`, `.PasswordConfirm.`,
`.PasswordExpiry.`) and the account-policy contract (`SYNO.Core.User.PasswordPolicy.`,
`.UsernamePolicy.`) do. A family whose scenario changes a setting DSM keeps once has a separate
settings contract, such as `TestAccSpeedLimitServiceContract`, which is a settings test.

### Recording and pinning

A recording is named `<api>.<method>.v<version>.<outcome>.json`, where the outcome is `ok`,
`err-<code>` (`err` without a code), `file` for a downloaded file, or `http-<status>`. It holds the
request's parameter names and the reply with every value replaced by its JSON type. The only values
kept are the HTTP status and DSM's error code. An object DSM keys by id or name rather than by field
is recorded with the one key `*`, where the method's `KeyedShapes` names it. An object that is null in
another reply keeps its keys and gains the key `?`. A download also keeps
its media type and whether it named an attachment, never the file's content. Later replies with the
same outcome are merged into the same file.

1. Delete `.shapes` (or the directory in `SHAPES`). The recorder merges into existing files, so an
   old directory carries keys from earlier runs.
2. Run `task test-acc-record` against the test DSM. It runs the whole acceptance suite with writes
   on and records into `SHAPES`, by default `.shapes` at the repository root.
3. Review the recordings (below).
4. Run `task fixtures:pin` (`go run ./tools/pinfixtures -from <SHAPES>`), with `SYNOLOGY_USERNAME`
   and `SYNOLOGY_ENDPOINT` still set as in the recording run. It pins nothing when a recording holds
   a value, or a key that names something of the test DSM: an address, an id, a `tfacc-` object, or
   that account or host. It also pins nothing when the run did not produce every pinned recording:
   run every contract, or delete a pinned recording DSM no longer gives. It prints every reply key
   the pinned recordings did not have. To pin a narrowed run (`RUN=…`), add `-partial`, which merges
   its recordings into the pinned ones: `task fixtures:pin -- -partial`.
5. Run `task test`. When a contract fails, extend the scenario or the fake until it passes.

Pinning leaves out `SYNO.API.Info`, whose reply lists every package installed on the DSM, and
session errors (106, 107, 119), which a live run may or may not meet.

The command cannot tell a shared folder called `media` from a field. Read every new key it prints
before committing, and keep none that names the test DSM, its accounts or its shared folders. An
object keyed by id or name belongs in its method's `KeyedShapes`.

### A new DSM version

The pinned fixtures belong to one DSM version, and the directory is named after it. For a new
version:

1. Record against a DSM running that version, as above.
2. Pin into a new directory, from the repository root:
   `go run ./tools/pinfixtures -from <recordings> -to internal/dsm/testdata/<version>`.
3. Change `Version` in `internal/testing/dsmfake/recorded.go` to the new directory name, and the
   tested release in `internal/dsm/systeminfo/systeminfo.go`.
4. Update the fake (`DefaultAPIs` and the replies) until `task test` passes.
5. Update the tested version in `README.md` and `templates/index.md.tmpl`, then run `task docs`.

Only the directory `dsmtest.Version` names is compared; remove the old one when it is no longer
needed.

## Adding an API family or resource

1. **Family methods.** Create `internal/dsm/<family>/methods.go`, with a package comment that names
   the API. Declare `Code…` constants with a comment saying when DSM answers each, a map of their
   meanings, one `Method…` variable per method, and the `Methods` list. Each `client.Method` needs:
   - `Versions` in order of preference, and the `Format` DSM advertises: `client.FormatJSON` for
     `requestFormat` `JSON`, otherwise `client.FormatRaw`. The client refuses a method whose format
     differs from DSM's.
   - `Kind: client.KindRead` for reads. The zero value is `KindWrite`: guarded and never re-sent.
   - For writes, `Checks`: the [write guard](#the-write-guard)'s rules for every name, path, id,
     external name or address the write carries, at least one of them identifying the object. A
     write to a setting group DSM keeps once is `Settings: true`, with `Optional` checks for any
     share, path or name it may carry.
   - `SessionCookie` sends the session in the `id` cookie as well, for handlers that do not read it
     from the body. `Timeout` gives a method that answers only when long work is done, such as a
     container build, longer than the provider's timeout.
   - `KeyedShapes` names the objects in a reply whose keys are ids or names.
   - Families that key writes by id call `c.SeeID(scope, id, name)` for every object they read, and
     for the object a create's reply names. A write that needs the account's password again sends
     `c.ConfirmPassword(ctx)`'s token as its `client.ConfirmParam` parameter, right before it.

   Add the family to the `methods` map in `internal/dsm/methods_test.go`.
2. **Reads and writes.** Put the model and reads, such as `List`, `Find` and `Names`, in
   `<family>.go`, using `dsm.Object` and the checked decoders (`DecodeList` for a list with a total,
   `DecodeArray` for a bare array, `DecodeKeyed` for an object keyed by id). Put one function per
   write in `write.go`, or in `<family>.go` when there are only a few. Serialise writes DSM refuses
   to overlap with `dsm.Serialize`, or with `dsm.SerializeAcross` when two Terraform runs must not
   overlap either, as permission writes on one shared folder do.
3. **Contract.** Write `internal/dsm/<family>/contract_test.go` with a `contract` function,
   `Test<Family>Contract` (fake, `dsmtest.FakeClient`, then `dsmtest.CheckShapes` with the API
   prefix) and `TestAcc<Family>Contract` (`acctest.Setup`). Name objects `dsmtest.Prefix` + token +
   suffix.
4. **Fake.** Add `internal/testing/dsmfake/<family>.go` with the handlers, the state and the helpers
   tests need. Register the family from an `init` with `register`, giving the API entries as DSM
   7.4.1 advertises them and a handler that takes `f.mu` itself; keep its state with `familyState`.
5. **Record and pin** the new family's shapes from a test DSM, then make `Test<Family>Contract` pass.
6. **Sweeps.** If the family creates named objects, add an `acctest.Kind` (`Name`, `Names`,
   `Delete`, `Find`) in its own file in `internal/testing/acctest`, and pass it to `acctest.Setup` in
   its tests. A kind whose objects live inside another kind's goes in that kind's `Before`.
7. **Service.** Create `internal/service/<family>` with `resource_<type>.go` and
   `data_source_<type>.go`: schema descriptions, `kit.ProviderDataFrom` in `Configure`, writes
   confirmed with `kit.Settle` or `kit.Converge` within `Budget(readBackBudget)`, a resource
   identity and `ImportState`. A resource for a setting group DSM keeps once is a
   `settingsgroup.Def` passed to `settingsgroup.New` when the group is a flat set of settings with
   at most a few write-only secrets; otherwise it calls `kit.ApplySettings` and the kit's other
   settings helpers itself. An apply that must be refused for what DSM holds is refused in
   `Def.Check` or `Def.Preflight`, or in `SettingsWrite.Check`, before anything is sent (see
   [design/architecture.md](design/architecture.md#settings-resources)). Its acceptance test follows
   [Settings tests](#settings-tests). An action implements `action.Action` and
   `action.ActionWithConfigure`. Add offline tests (`resource.UnitTest`, `acctest.FakeFactories`)
   and acceptance tests (`acctest.Setup`, `acctest.LiveFactories`, `acctest.LiveConfig`). Actions
   are tested through a resource's `lifecycle { action_trigger { ... } }`, as `TestActionTrigger` in
   `internal/provider` does, with `tfversion.SkipBelow(tfversion.Version1_14_0)`; the testing
   framework has no step that invokes an action directly.
8. **Registration.** List the constructors in the package's `Family` (`family.go`: `Resources`,
   `DataSources`, `Actions`), and add the family to `families` in `internal/provider/provider.go`,
   keeping both sorted.
9. **Examples.** Add `examples/resources/synology_<type>/resource.tf`, `import-by-string-id.tf` and
   `import-by-identity.tf`, `examples/data-sources/synology_<type>/data-source.tf`, or
   `examples/actions/synology_<type>/action.tf`.
10. **Documentation.** Write what the type manages, refuses and leaves alone in its schema
    descriptions, then run `task docs`; its page is the type's only documentation. Add the family or
    type to the table in `design/architecture.md`, and its design to the matching section there.
    `README.md` and `templates/index.md.tmpl` stay as they are unless every resource gains a
    behaviour (see [Documentation](#documentation)).

## Documentation

`docs/` is generated; do not edit it. `task docs` runs `tfplugindocs`, which builds the provider,
reads its schema through Terraform and writes:

- `docs/index.md` from `templates/index.md.tmpl`, the provider schema and
  `examples/provider/provider.tf`;
- a page per resource, data source and action from its schema descriptions and its files in
  `examples/`: `resource.tf`, `import-by-string-id.tf` (an `import` block with `id`) and
  `import-by-identity.tf` (an `import` block with `identity`), `data-source.tf`, or `action.tf`.

The schema descriptions are the reference documentation, so write them as complete, plain sentences.

Each fact has one home, so that adding a type never means editing a list somewhere else:

| What | Where |
|---|---|
| What one type manages, refuses, leaves alone and does on destroy | Its schema descriptions, and so its page in `docs/` |
| What every resource shares: credentials, TLS, sign-in, settings resources, write-only secrets | `templates/index.md.tmpl`, the provider page |
| What the provider is, how to start, how versions work | `README.md`, which links to `docs/` for everything else |
| How and why it is built, with the family table | `design/architecture.md` |

`docs/` is the users' only list of types, and the family table in `design/architecture.md` the one
other list. Never write a count of types, or a list of every type that has some property, in
`README.md` or the template: a new type makes it wrong, and nothing checks it. Write a shared rule so
that it holds for every type ("where a resource has `deletion_protection`, …"), or name examples with
"such as".

`task docs:check` regenerates `docs/`, fails when the result differs from Git's index (`git diff
--exit-code -- docs`) or adds a page Git does not have, and validates the pages with `tfplugindocs
validate`. Stage a regenerated page, new or changed, before running it.

`task fmt` runs `go fmt` and formats the examples with `terraform fmt`.

## Continuous integration

[`.github/workflows/pipeline.yaml`](.github/workflows/pipeline.yaml) runs on every pull request to
`main`, every push to it, and on demand, in these jobs:

| Job | Does |
|---|---|
| `discovery` | Computes the version with GitVersion and decides whether the run releases (see [Releases](#releases)). |
| `build` | `go mod tidy -diff`, build, `go vet` (also as linux/386, so test code compiles on 32-bit platforms, and as Windows), golangci-lint, the offline tests with the [CLI tests](#offline-tests) on a fresh build, the tests of `task test-race` under the race detector, the docs check, `terraform fmt` on the examples, a scan of everything added since the last release for real IPv4 and e-mail addresses (`.github/scripts/scan-diff.sh`), and a snapshot of the release build for every platform. Each step reports even when an earlier one failed, so one run shows every problem. The race test and the scan only report: a failure is an error annotation and a line in the run summary, the job stays green and a release goes on. |
| `windows` | The offline tests of `internal/dsm`, `internal/client` and `internal/provider` on Windows, which has a file lock and paths of its own. It only reports too: a failure makes the run red and does not stop a release. |
| `gate` | The single required check: it fails unless `discovery` and `build` both ended in success, so a skipped job fails it as well. It does not look at `windows`. |
| `notes` | Writes the release notes with git-cliff, when the run releases. It is a job of its own so that git-cliff never runs beside the signing key or a token that can write. |
| `release` | Tags and publishes the version, when `discovery` says the run releases. |

The acceptance tests do not run in CI. They need a test DSM, and a runner that could reach one would
run every pull request's code next to it, on a public repository. Run them as the checklist below
says before such a change is merged.

## Releases

`main` is the only long-lived branch, and a push to it that changes what a consumer downloads is
released: Go code, `go.mod` or `go.sum`, `docs/` (the registry shows each version's own pages, so a
documentation fix reaches it only with a release), `terraform-registry-manifest.json` or
`.goreleaser.yml`. Every other change (the README, `design/`, CI, repository configuration) rides
out with the next release; its notes cover every commit since the last tag. Examples and templates
reach consumers through `docs/`, which the docs check keeps in step with them.

### Versions

[`GitVersion.yaml`](GitVersion.yaml) derives the version from the messages of the commits since the
last tag. Patterns match at the start of any line of a message and ignore case; one release takes the
strongest bump among its commits.

| Commit | Bump | From 0.1.0 |
|---|---|---|
| `fix:`, `docs:`, `chore(deps):` or anything else | patch | 0.1.1 |
| `feat:` | minor | 0.2.0 |
| A `<type>!:` subject, or a line starting `BREAKING CHANGE:` | minor, while below 1.0 | 0.2.0 |
| `+semver: major` on a line of its own, or a raised `next-version` | major | 1.0.0 |

Because the patterns match any line, a body line that merely starts like a marker, such as
`Note!: …`, counts as one; keep prose in commit bodies from starting with `word!:`.

A breaking change bumps the minor here, unlike in emberstack/terraform, where it bumps nothing:
consumers pin a minor series (`~> 0.1.0`, as the README advises), so a break shipped as a patch would
reach them without their asking. When 1.0 is cut, change the breaking rule to bump the major, in
`GitVersion.yaml`, `cliff.toml` and the README's Versions section together.

### Release notes

[`cliff.toml`](cliff.toml) renders the notes from the commits since the last tag, breaking changes
first. Its breaking-change patterns must recognise exactly what `GitVersion.yaml`'s do, both anchored
per line and case-insensitive (`(?im)`): a marker one of them sees and the other does not makes the
version and the notes describe different releases.

GitVersion and git-cliff are pinned to exact versions in `pipeline.yaml`. Renovate does not follow these
two: raise them by hand.

### The release job

1. Checks that the tag does not exist on the remote yet; a published tag is never moved.
2. Fails, naming them, when the signing secrets are missing.
3. Takes the notes the `notes` job wrote, and keeps them outside the checkout: GoReleaser refuses a
   dirty tree.
4. Imports the signing key, tags the commit locally (the tag is not pushed), and runs GoReleaser:
   an archive per platform, `terraform-provider-synology_<version>_SHA256SUMS`, its detached binary
   GPG signature (`…_SHA256SUMS.sig`) and `…_manifest.json`, uploaded to a draft release.
5. Verifies the signature and the checksums, and that the draft holds every archive and those three
   files.
6. Publishes the draft with the notes. Publishing creates the tag at the built commit, and the
   registry's webhook takes the version in.

A run that fails before the last step leaves at most a draft and no tag, and the next run replaces
the draft. A published version is never changed or replaced: consumers' lock files hold its
checksums. A bad release is fixed by the next one.

### Signing key and secrets

The `release` job runs in the GitHub environment `release`, which only `main` may deploy to, and
reads `ES_TERRAFORM_IO_GPG_PRIVATE_KEY` (ASCII-armored) and `ES_TERRAFORM_IO_GPG_PASSPHRASE` from
it. The key is RSA, because the registry refuses ECC keys, and its public half is registered with
the `emberstack` public namespace in HCP Terraform (Registry > Public namespaces > emberstack >
Settings), from which the Terraform Registry publishes. To rotate it, register the new public key
first, then replace the two secrets; keep the old public key registered.

### A release build locally

`task release:snapshot` runs `goreleaser check` and builds every archive and the checksums into
`dist/`, unsigned and unpublished.

## Before sending a change

- [ ] `task fmt`
- [ ] `task lint`
- [ ] `task test`
- [ ] `task docs:check`
- [ ] `terraform fmt -check -recursive examples`
- [ ] `bash .github/scripts/scan-diff.sh <last release tag>`, which looks for real IPv4 and
      e-mail addresses. Host, account and shared-folder names it cannot tell: read the diff for those.
- [ ] For a change to the client, a family, a method or the fake: `task test-acc-write` on a test
      DSM, and a new recording and pin when DSM's replies differ from the pinned shapes.
- [ ] The commit subject (or the pull request title, for a squash merge) says what the release is:
      `feat:` for a feature, `<type>!:` or a `BREAKING CHANGE:` footer for a break (see
      [Versions](#versions)).
