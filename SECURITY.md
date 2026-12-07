# Security policy

## Reporting a vulnerability

Use GitHub's private vulnerability reporting:
[**Security → Report a vulnerability**](https://github.com/emberstack/terraform-provider-synology/security/advisories/new).
Please do not open a public issue for a security problem.

If that page is unavailable to you, open an issue containing only a request for a private channel:
no details, no reproduction, no affected version. A maintainer will open one and follow up there.

## Scope

This repository is a Terraform provider. It runs on the machine that runs Terraform, signs in to a
DSM with the credentials it is given, and changes DSM's configuration through its Web API. Reports
that make sense here are:

- a secret (the DSM password, a write-only `_wo` value, a sharing link's id or URL) reaching state, a
  plan, a log, a diagnostic or a URL where the documentation says it does not;
- the provider accepting a DSM certificate that `ca_file` or `tls_spki_sha256` should have refused,
  following a redirect, or sending a request over plain HTTP;
- a write landing on an object the configuration does not name, or one of the lockout guards (the
  provider's own account, DSM's own certificate, ports and SSH) failing to stop a change it is
  documented to refuse;
- a script task running without `allow_script_tasks`, or a root-owned one without
  `allow_root_tasks`;
- a supply-chain problem in the build or release: a compromised or mutable workflow action, an
  over-scoped token, a release whose checksums or signature do not verify.

## Out of scope

- Vulnerabilities in DSM itself, in Terraform or in the plugin framework. Report those upstream; if
  the provider needs to change in response, open an issue here referencing the upstream advisory.
- Findings that assume an attacker already holds the DSM account the provider signs in with, or
  write access to the consumer's state. At that point the account or the state is the exposure.
- `insecure_skip_verify = true` behaving as documented: it turns certificate checks off, and the
  provider warns on every run while it is on.

## Values that reach state by design

Terraform keeps state as written, so protect it. These look like leaks and are documented behaviour:

- `synology_filestation_sharing_link` keeps the link's `id` and `url` in state, as sensitive values:
  they are bearer secrets.
- `synology_filestation_file` with `content` or `content_base64`, `synology_container_project` with
  `content` or `spec`, and the script tasks with `script` keep that content in state. Their
  write-only counterparts (`content_wo`, `compose_file`, `script_wo`) exist for secrets.

## Release signing

Every release's `SHA256SUMS` file is signed with the project's GPG key, whose public half is
registered in the Terraform Registry under the `emberstack` namespace; `terraform init` verifies it.
A release whose signature or checksums do not verify is in scope: report it, and do not use it.
