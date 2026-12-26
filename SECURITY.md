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
  following a redirect, or sending a request over plain HTTP to an `https://` endpoint;
- a write landing on an object the configuration does not name, or on another NAS than the one a
  resource is bound to;
- a supply-chain problem in the build or release: a compromised or mutable workflow action, an
  over-scoped token, a release whose checksums or signature do not verify.

## Out of scope

- Vulnerabilities in DSM itself, in Terraform or in the plugin framework. Report those upstream; if
  the provider needs to change in response, open an issue here referencing the upstream advisory.
- Findings that assume an attacker already holds the DSM account the provider signs in with, or
  write access to the consumer's state. At that point the account or the state is the exposure.
- `insecure_skip_verify = true` and an `http://` endpoint behaving as documented. The first turns
  certificate checks off. The second has none and no encryption: the password and every other secret
  cross the network in clear text. The provider does not warn about either.
- A configuration that DSM applies as written. The provider does not harden DSM and does not judge
  what it is told to do: a script task runs as the owner the configuration names, `root` included,
  and a change can weaken DSM, or lock out the account the provider signs in with, or change that
  account's password. Some resources refuse some of these changes; that is a convenience, not a
  security boundary.

## Values that reach state by design

Terraform keeps state as written, so protect it. These look like leaks and are documented behaviour:

- `synology_filestation_sharing_link` keeps the link's `id` and `url` in state, as sensitive values:
  they are bearer secrets.
- What the configuration gives as ordinary content stays in state: `synology_filestation_file` with
  `content` or `content_base64`, `synology_container_project` with `content` or `spec`,
  `synology_filestation_cloud_init` with `user_data`, `synology_filestation_iso` with `files` or
  `files_base64`, and the script tasks with `script`. For secrets, use `content_wo`,
  `content_base64_wo`, `compose_file`, `user_data_wo` or `script_wo`; an ISO image has no such form.
- The data sources of the script tasks read the task's script into state.
- Importing a file, a project or a script task copies the file's content, the compose file or the
  script DSM holds into the plan and state, also when the configuration uses the write-only form. The
  next apply then removes it from state, but not from older copies of the state or from saved plans:
  change a secret that was imported this way.
- `synology_notification_webhook` reads the `body` of a `post` or `put` webhook back from DSM into state
  and shows it in plans. A token belongs in `url_wo` or `headers_wo`, which are never read back.
- `synology_appportal_reverse_proxy` and the data source `synology_appportal_reverse_proxies` keep the
  values of a rule's custom headers in state, an `Authorization` header included.

One diagnostic carries text from DSM by design: when the build of a `synology_container_project` with
`content` or `spec` fails, the error ends with compose's output, which can include what the project's
own containers print. With `compose_file`, the output is left out.

## Release signing

Every release's `SHA256SUMS` file is signed with the project's GPG key, whose public half is
registered in the Terraform Registry under the `emberstack` namespace; `terraform init` verifies it.
A release whose signature or checksums do not verify is in scope: report it, and do not use it.
