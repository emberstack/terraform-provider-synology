---
page_title: "Synology DSM Provider"
description: |-
  Manages Synology DSM through its Web API. The account must not use 2-factor authentication. Its password is read from SYNOLOGY_PASSWORD or from the file named in SYNOLOGY_PASSWORD_FILE, never from configuration.
---

# Synology DSM Provider

Manages Synology DSM through its Web API. The account must not use 2-factor authentication. Its password is read from `SYNOLOGY_PASSWORD` or from the file named in `SYNOLOGY_PASSWORD_FILE`, never from configuration.

## Requirements

- Terraform 1.11 or later: resource secrets are write-only attributes. Import blocks with `identity` need 1.12 or later, and actions 1.14 or later.
- DSM 7.4.1. Other versions are not tested.
- A DSM account in the `administrators` group, without 2-factor authentication. A dedicated account that no person signs in with is best.
- Network access to DSM's Web API, over HTTPS. An `http://` endpoint works too, but nothing encrypts it: the password and every other secret cross the network in clear text.
- For a type that manages a DSM package's feature, such as Container Manager, that package.

## Example Usage

```terraform
terraform {
  required_providers {
    synology = {
      source = "emberstack/synology"
    }
  }
}

# The password comes from SYNOLOGY_PASSWORD or the file named in
# SYNOLOGY_PASSWORD_FILE, never from configuration. The account must be in
# administrators and must not use 2-factor authentication.
provider "synology" {
  endpoint = "https://nas.example.com:5001"
  username = "terraform"
}
```

## Credentials and environment

The password is read only from `SYNOLOGY_PASSWORD` or from the file named in `SYNOLOGY_PASSWORD_FILE`; set one, not both. It never reaches configuration, state or a saved plan. The file must be a regular file of at most 4096 bytes, so a pipe such as a shell's `<(...)` is refused. Trailing line breaks and a UTF-8 byte order mark are ignored; an empty file and one with a NUL byte, such as UTF-16 text, are refused. Let only the account that runs Terraform read it; the provider does not check that.

Every attribute in the schema below falls back to the environment variable its description names, and a value set in the provider block wins. An empty string in the block counts as unset; `false` and an empty set do not, and override the variable. Every attribute must be known when the provider is configured. Settings that conflict are refused whichever source they come from. The variable of a boolean attribute takes a value such as `true` or `false`; any other text is an error.

The provider honours `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`. When the proxy's own address is an `https://` one, `ca_file`, `tls_spki_sha256` and `insecure_skip_verify` apply to the proxy's certificate too.

`SYNOLOGY_RECORD_SHAPES` names a directory that receives the key-and-type structure of every DSM reply, without values, for comparing DSM versions. Object keys are kept, and in a few replies they are names, such as those of accounts, shared folders or installed packages: read a recording before you share it. The variables the acceptance tests use are described in [DEVELOPMENT.md](https://github.com/emberstack/terraform-provider-synology/blob/main/DEVELOPMENT.md).

## TLS

By default, DSM's certificate must chain to the system's roots and name the endpoint's host. `ca_file` replaces the system's roots with a PEM bundle. `tls_spki_sha256` pins the certificate's public key, which suits DSM's self-signed certificate: without `ca_file` the pin is the only check, and with it the CA and host name are checked too. `insecure_skip_verify` turns every check off, so any server can pass for DSM. None of the three is used for the connection to an `http://` endpoint.

A certificate with a new key, whether created, imported or renewed in Control Panel > Security > Certificate, needs a new pin: list the new pin next to the old one before the change, and remove the old one after it. To compute the pin of the certificate DSM presents:

```sh
openssl s_client -connect nas.example.com:5001 </dev/null 2>/dev/null \
  | openssl x509 -pubkey -noout \
  | openssl pkey -pubin -outform der \
  | openssl dgst -sha256 -binary | openssl base64
```

Check the result against the certificate in DSM before trusting it: the command reads what the network delivers.

## Sign-in and sessions

- Every request is a POST with no query string, so nothing secret appears in a URL. An `https://` endpoint needs TLS 1.2 or later. Redirects are never followed.
- The provider signs in on the first call that needs a session, not when it is configured, so `synology_api_info` can check the endpoint and TLS settings without credentials.
- Each provider process signs in under its own session name, so parallel Terraform runs do not end each other's sessions.
- A rejected sign-in is not tried again: every later call fails with the same error, so a wrong password costs one failed sign-in per provider configuration, not one per resource.
- An account that needs 2-factor authentication is refused with an error that says so. An account outside `administrators` signs in, but DSM refuses the provider's calls, and the error says that the account must be in `administrators`.
- When DSM ends the session, the provider signs in again. A read is sent once more; a write is not, because DSM may have acted on it. After more than three such drops in a row, the provider stops signing in for the rest of the run.
- The provider signs out when Terraform stops it. A session it cannot end in time expires on DSM's idle timer.

## How the provider behaves

- **Never adopts.** Creating a resource refuses an object DSM already has under the same name, path or other key; import it to bring it under management. Settings resources (below) are the exception.
- **Complete sets.** A resource whose page says it holds a complete set, such as a shared folder's permissions or a group's members, removes what DSM has and the configuration does not list. Creating one refuses to remove or change what DSM already has, because the plan of a new resource cannot show it: import it to review the difference as a diff. An update stops when DSM's set changed after the plan, instead of overwriting changes nobody reviewed.
- **Every write is read back.** After a write, the provider reads DSM until it shows the change, for longer where DSM restarts a service or works in the background. A change DSM accepts but never shows is an error. When DSM reports an error for an update, a delete or a file write that took effect anyway, the provider warns instead.
- **Unknown outcomes are read, never re-sent.** When the reply to a write is lost, the provider does not send it again; it reads DSM to find out what happened. An object that a create with a lost reply may have made is saved as tainted, unless the provider can tell it is the one it asked for, such as a file with the configured content: check it in DSM, then `terraform untaint` it to keep it, or delete it in DSM to have the next apply create it. A created object that reads back differently from the configuration is saved as tainted too.
- **Replaced objects are refused.** State records the ID DSM gave an object, such as a group's gid or a shared folder's UUID. An object under the same name with another ID was deleted and created again outside Terraform, and the provider refuses to change or delete it. A resource that belongs to such an object, such as a shared folder's permissions, leaves state with a warning instead, and the next plan creates it on the new object.
- **Changes the provider does not make in place are refused.** Where the provider could make a change only by replacing an object, and so lose what it holds or what refers to it, such as renaming a user or moving a shared folder to another volume, the plan refuses it; the attribute's description says so. Make the change in DSM and import the result. Changing the `path` of a File Station folder or file moves it in place.
- **Deletion protection.** Where a resource has `deletion_protection`, it is true by default and after import, and Terraform refuses to delete the object. Set it to false and apply first, or stop managing the object with a `removed` block.
- **Destroy.** Destroying a resource deletes its object unless its page says otherwise: a settings resource, for example, leaves DSM as it is.
- **The configuration decides.** The provider applies what the configuration says and leaves it to DSM to refuse it. That includes changes to DSM's built-in users and groups, and changes that weaken DSM, lock out the account the provider signs in with, or change that account's password. A type's page names the changes that type refuses itself.
- **Held while unavailable.** A shared folder can disappear from DSM while its volume is degraded or unmounted. A protected `synology_share` that DSM no longer lists stays in state with a warning, and plans fail until it is back or the configuration says what to do. What lives in a shared folder DSM does not list, such as its permissions, folders and files, stays in state unchanged, with a warning.
- **Write-only secrets.** Attributes whose names end in `_wo` never reach state or a plan. Importing a file, a container project or a script task, however, copies the content DSM holds into state, also when the configuration uses a write-only form. Each description says when the value is sent: usually on create, whenever its `*_wo_version` changes, and when DSM needs it for a change. When DSM does not acknowledge a write that carried a secret, the previous version stays in state, so the next apply sends the secret again.
- **Diagnostics** never contain a secret, a URL or a DSM reply body, except where a page says so.

## NAS binding

Every resource is bound to the NAS it was created on or imported from: its private state records a digest of the model and serial number DSM reports (Control Panel > Info Center). A read, a plan of a resource that exists, an update and a delete through an endpoint that reaches another NAS are refused with "Resource belongs to another NAS" before the resource reads or writes anything. Data sources and actions are not bound: they read or act on whatever NAS the endpoint reaches.

When a resource is refused as bound to another NAS:

1. If the endpoint reaches the wrong NAS, point it at the NAS the resource belongs to.
2. If this NAS replaced that one (a migration, a hardware replacement, or a Synology High Availability failover that changed the serial number DSM reports), set `allow_nas_rebind` for one `terraform apply` that refreshes. Each bound resource is then rebound to this NAS with a warning. A run with `-refresh=false` does not save the new binding of a resource whose configuration did not change, and its plan warns so. Remove the setting once every resource is rebound.
3. Otherwise, remove the resource from state (a `removed` block, or `terraform state rm`) and import it from the NAS the endpoint reaches.

The binding has limits:

- A DSM that reports no serial number cannot be managed: every resource operation fails with "Cannot tell which NAS the provider reaches".
- A saved plan that only creates is not bound: the create binds each new object to the NAS the endpoint reaches when the plan is applied.
- `terraform apply -refresh=false` that replaces a tainted object is bound only by that plan, since Terraform does not show the provider the tainted object's own binding. The resource's own checks still apply. Plan with a refresh when the endpoint may have changed.
- The binding is an unkeyed SHA-256 digest. It tells NASes apart; it does not protect the serial number, which is printed on the NAS.

## Settings resources

A settings resource manages a group of settings DSM keeps once, such as a file service, Auto Block or the time zone. The group always exists, so nothing is created, adopted or deleted.

- A setting left unset is not managed: state shows what DSM has, and the plan never changes it.
- Import takes the ID its page names: a fixed one, such as `smb`, or, for one of several groups of a kind, that group's key.
- An apply writes only what the configuration changes, as DSM wants it, and reads DSM back until every configured setting shows.
- Where DSM changes related settings itself, a plan that changes one setting shows the group's unset settings as known after apply.
- Destroying the resource leaves DSM's settings as they are.

## Limitations

- Accounts with 2-factor authentication cannot be used.
- DSM 7.4.1 is the only version tested.
- Only local users and groups are managed; domain and LDAP accounts are not.
- A type's page says what that type refuses or leaves alone. The DSM features no type manages, such as Let's Encrypt certificates, firewall writes and S.M.A.R.T. schedules, are listed under [Limitations in the design](https://github.com/emberstack/terraform-provider-synology/blob/main/design/architecture.md#limitations).

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `allow_nas_rebind` (Boolean) Every resource is bound to the NAS it was created on or imported from, by DSM's model and serial number, and refused when the endpoint reaches another NAS. With `allow_nas_rebind`, such a resource is bound to the NAS the endpoint reaches now, with a warning, instead. Set it for one run that refreshes (not `-refresh=false`, which saves the new binding only for resources the run changes) after this NAS replaced the old one (a migration, a hardware replacement, or a Synology High Availability failover to a node that reports another serial number), then remove it. Defaults to `false`. Falls back to `SYNOLOGY_ALLOW_NAS_REBIND`.
- `ca_file` (String) PEM bundle used as the only trust anchor for DSM's certificate. Conflicts with `insecure_skip_verify`. Falls back to `SYNOLOGY_CA_FILE`.
- `endpoint` (String) DSM origin, such as `https://nas.example.com:5001`. An `http://` origin works too, but nothing encrypts the connection: the password travels in clear text, and `ca_file`, `insecure_skip_verify` and `tls_spki_sha256` are not used for the connection to DSM. Falls back to `SYNOLOGY_ENDPOINT`.
- `insecure_skip_verify` (Boolean) Skip TLS certificate and hostname verification, so any server can pass for DSM. Defaults to `false`. Falls back to `SYNOLOGY_INSECURE_SKIP_VERIFY`.
- `timeout` (String) Timeout for one request attempt, as a Go duration such as `90s`. Defaults to `60s`. Falls back to `SYNOLOGY_TIMEOUT`.
- `tls_spki_sha256` (Set of String) Pins DSM's certificate by its public key: SHA-256 hashes of the certificate's SubjectPublicKeyInfo, base64-encoded. With pins set, DSM is accepted only when its certificate's public key matches one; the CA and hostname are not checked unless `ca_file` is also set, and then both checks apply. Conflicts with `insecure_skip_verify`. Falls back to `SYNOLOGY_TLS_SPKI_SHA256`, a comma-separated list.
- `username` (String) DSM account, without 2-factor authentication. Falls back to `SYNOLOGY_USERNAME`.
