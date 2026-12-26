# terraform-provider-synology

A Terraform provider for Synology DSM. It manages DSM through its Web API: local accounts and their
permissions, shared folders and the files in them, Container Manager, Task Scheduler, packages,
certificates, file services, security, system settings and storage, among others. It is built on
the Terraform Plugin Framework (protocol 6) and tested against DSM 7.4.1-90080 Update 2. Its source
address in the Terraform Registry is `emberstack/synology`.

## Documentation

The reference is generated from the provider's schema and examples into [`docs/`](docs/), and the
Terraform Registry shows the same pages for each release:

- [The provider page](docs/index.md): configuration, credentials and TLS, how the provider treats
  DSM's objects, the NAS binding, settings resources and the limitations that apply to all of them.
- [Resources](docs/resources/), [data sources](docs/data-sources/) and [actions](docs/actions/): one
  page per type, with what it manages, an example and every attribute.

## Requirements

- Terraform 1.11 or later: resource secrets are write-only attributes. Import blocks with `identity`
  need 1.12 or later, and actions 1.14 or later.
- DSM 7.4.1. Other versions are not tested.
- A DSM account in the `administrators` group, without 2-factor authentication.
- Network access to DSM's Web API. Use HTTPS: an `http://` endpoint works too, but nothing encrypts it.
- For a type that manages a DSM package's feature, such as Container Manager, that package.

## Quick start

```hcl
terraform {
  required_providers {
    synology = {
      source = "emberstack/synology"
    }
  }
}

# The password comes from SYNOLOGY_PASSWORD or the file named in
# SYNOLOGY_PASSWORD_FILE, never from configuration.
provider "synology" {
  endpoint = "https://nas.example.com:5001"
  username = "terraform"
}

resource "synology_share" "docker" {
  name        = "docker"
  volume      = "/volume1"
  description = "Container configuration and data"
}
```

```sh
export SYNOLOGY_PASSWORD_FILE="$HOME/.config/synology/password" # readable by its owner only
terraform init
terraform plan
```

Every provider attribute can also come from an environment variable. DSM's certificate is checked
against the system's roots unless `ca_file` names another CA or `tls_spki_sha256` pins its key, which
suits DSM's self-signed certificate. The [provider page](docs/index.md) describes both.

## How it treats your NAS

The [provider page](docs/index.md#how-the-provider-behaves) has the details; in short:

- Creating never takes over an object DSM already has: import it instead. Settings DSM keeps once,
  such as a file service's, are managed where they are.
- Every write is read back until DSM shows it. A write whose reply was lost is never sent again: the
  provider reads DSM to find out what happened.
- Objects that hold data, such as users, shared folders and iSCSI LUNs, have `deletion_protection`,
  true by default.
- Passwords, keys and other secrets are write-only attributes (names ending in `_wo`): they never
  reach state or a plan. Importing a file, a container project or a script task does copy its
  content into state.
- Every resource is bound to the NAS it was created on or imported from, so an endpoint that now
  reaches another NAS cannot read, change or delete what is there.

## Versions

Every release is a `vX.Y.Z` tag with a GitHub release, from which the Terraform Registry publishes
it. `terraform init` checks each download against the release's checksums and their GPG signature.
While the version is below 1.0:

- a **patch** release (0.1.**1**) fixes, documents or updates dependencies, and changes nothing a
  configuration relies on;
- a **minor** release (0.**2**.0) adds features or makes a breaking change, such as a renamed
  attribute, a changed default, or a value refused that was accepted before. Its notes list breaking
  changes first, under Breaking Changes.

Pin a minor series and read the notes before moving to the next one. Each release's notes carry the
`required_providers` block that pins its series, such as `version = "~> 0.1.0"`. 1.0 will be cut
deliberately; from then on a breaking change bumps the major.

## Development

[DEVELOPMENT.md](DEVELOPMENT.md) describes how to build, test and release the provider, and
[design/architecture.md](design/architecture.md) its design. [SECURITY.md](SECURITY.md) says how to
report a vulnerability, and [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) how we work together.

## Licence

MIT. See [LICENSE](LICENSE).
