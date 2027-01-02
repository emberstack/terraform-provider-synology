# Architecture

This document describes the provider as it is built: its layers, how it talks to DSM, the patterns its resources share, how it is tested, and the DSM 7.4.1 behaviour the code relies on. [DEVELOPMENT.md](../DEVELOPMENT.md) says how to build, test and debug it, and [README.md](../README.md) how to use it.

## Overview

terraform-provider-synology manages Synology DSM through its Web API. It is built on terraform-plugin-framework v1.19.0 and serves plugin protocol 6.

| Item | Value |
|---|---|
| Provider type | `synology`; every resource, data source and action is `synology_<name>` |
| Source address | `registry.terraform.io/emberstack/synology`, written `emberstack/synology` in `required_providers` (`provider.Address`, in `internal/provider/address.go`) |
| Go module | `github.com/emberstack/terraform-provider-synology` |
| DSM | Built and tested against DSM 7.4.1-90080 Update 2 |
| Terraform | 1.11 or later, because resource secrets are write-only attributes; import blocks with `identity` need 1.12 or later, and actions 1.14 or later |
| DSM account | A member of `administrators`, without 2-factor authentication |

The provider's types are grouped in families. Each family is a service package, `internal/service/<family>`, and, except `apiinfo`, which reads the client's API list, a DSM package of the same name, `internal/dsm/<family>`. Each type's page in [docs/](../docs/) says what it manages.

| Family | Resources | Data sources | Actions |
|---|---|---|---|
| `user` | `synology_user` | `synology_users`, `synology_user` | |
| `group` | `synology_group`, `synology_group_members` | `synology_groups`, `synology_group` | |
| `accountpolicy` | `synology_user_password_policy` | `synology_username_policy` | |
| `delegation` | `synology_delegated_roles` | | |
| `apppriv` | `synology_app_privileges` | | |
| `speedlimit` | `synology_speed_limit`, `synology_speed_limit_service` | | |
| `share` | `synology_share`, `synology_share_permissions` | `synology_shares`, `synology_share`, `synology_share_permissions`, `synology_share_snapshots` | `synology_share_recycle_bin_empty`, `synology_share_permission_report` |
| `nfsprivilege` | `synology_share_nfs_privileges` | `synology_share_nfs_privileges` | |
| `quota` | `synology_quota_user`, `synology_quota_group` | `synology_quota_user`, `synology_quota_group` | |
| `acl` | `synology_acl` | `synology_acl` | |
| `filestation` | `synology_filestation_folder`, `synology_filestation_file`, `synology_filestation_cloud_init`, `synology_filestation_iso`, `synology_filestation_iso_mount`, `synology_filestation_sharing_link` | `synology_filestation_path` | |
| `container` | `synology_container_project`, `synology_container_network`, `synology_container_registry`, `synology_container_image` | `synology_container_projects`, `synology_container_networks`, `synology_container_registries`, `synology_container_images` | `synology_container_start`, `synology_container_stop`, `synology_container_restart` |
| `task` | `synology_task_scheduled_script`, `synology_task_triggered_script` | `synology_tasks`, `synology_task_scheduled_script`, `synology_task_triggered_script` | `synology_task_run` |
| `pkgcenter` | `synology_package`, `synology_package_settings` | `synology_packages`, `synology_package_catalog`, `synology_package_eula` | |
| `certificate` | `synology_certificate`, `synology_certificate_service_binding` | `synology_certificates`, `synology_certificate` | |
| `appportal` | `synology_appportal_reverse_proxy`, `synology_appportal_access_control_profile`, `synology_appportal_application`, `synology_appportal_options` | `synology_appportal_reverse_proxies`, `synology_appportal_access_control_profiles`, `synology_appportal_applications` | |
| `webdsm` | `synology_webdsm_external_access` | | |
| `ddns` | | `synology_ddns_external_ip`, `synology_ddns_interfaces` | |
| `security` | `synology_security_autoblock`, `synology_security_autoblock_entry`, `synology_security_account_protection`, `synology_security_dos_protection`, `synology_security_advisor`, `synology_security_advisor_alert` | `synology_firewall`, `synology_firewall_profiles`, `synology_firewall_profile`, `synology_firewall_adapters`, `synology_firewall_geoip_countries`, `synology_system_services` | |
| `snmp` | `synology_snmp` | | |
| `terminal` | `synology_terminal` | | |
| `network` | | `synology_network_interfaces`, `synology_network_bonds` | |
| `fileservice` | `synology_fileservice_smb`, `synology_fileservice_smb_dfs_links`, `synology_fileservice_nfs`, `synology_fileservice_nfs_advanced`, `synology_fileservice_afp`, `synology_fileservice_ftp`, `synology_fileservice_ftp_security`, `synology_fileservice_ftp_chroot_rules`, `synology_fileservice_sftp`, `synology_fileservice_rsync`, `synology_fileservice_rsync_account`, `synology_fileservice_ws_discovery`, `synology_fileservice_transfer_log`, `synology_fileservice_time_machine`, `synology_fileservice_tftp`, `synology_fileservice_reflink_copy` | | |
| `region` | `synology_time`, `synology_region`, `synology_time_server` | `synology_time_zones` | |
| `notification` | `synology_notification_mail`, `synology_notification_webhook`, `synology_notification_rule_template`, `synology_notification_variables` | | |
| `power` | `synology_power_recovery`, `synology_power_disk_hibernation`, `synology_power_hardware` | | |
| `indexing` | `synology_media_indexing`, `synology_media_indexing_folders` | | |
| `universalsearch` | `synology_universal_search`, `synology_universal_search_folder` | | |
| `resourcemonitor` | `synology_resource_monitor`, `synology_resource_monitor_alarm` | | |
| `support` | `synology_support_access` | | |
| `upgrade` | `synology_dsm_update` | | |
| `configbackup` | | `synology_config_backup` | |
| `storage` | `synology_storage_scrubbing_schedule`, `synology_storage_space_reclamation_schedule`, `synology_storage_dedupe_schedule`, `synology_storage_smart_test_task` | `synology_storage_volumes`, `synology_storage_volume`, `synology_storage_pools`, `synology_storage_disks` | |
| `surveillancestation` | `synology_surveillancestation_camera`, `synology_surveillancestation_time_lapse_task`, `synology_surveillancestation_notification_filters`, `synology_surveillancestation_license` | | |
| `iscsi` | `synology_iscsi_lun`, `synology_iscsi_target` | `synology_iscsi_luns`, `synology_iscsi_targets` | |
| `systeminfo` | | `synology_system_info` | |
| `apiinfo` | | `synology_api_info` | |

### Principles

| Principle | How the code holds it |
|---|---|
| No connection secret in state, plan, logs, URLs or errors | The password comes only from `SYNOLOGY_PASSWORD` or the file named in `SYNOLOGY_PASSWORD_FILE`, never from configuration, so it cannot reach a saved plan. The client holds the password, session id and token as `client.Secret` values, which print as `[redacted]` and refuse to marshal. Error messages carry API and method names, codes, fixed text and object names only, and a diagnostic shows an error's text only when the error is known to be safe. The debug log has one line per request to DSM, with API, method, version, attempt, status, duration and size, and never a parameter, a header or a reply. |
| Resource secrets are write-only | Every resource secret, such as `password_wo`, `content_wo` or `private_key_wo`, is a write-only attribute with a `*_wo_version` companion ([Write-only secrets](#write-only-secrets)). It is sent on create and whenever the version changes; state holds null for it. A secret DSM returns, such as a CHAP password or the SNMP community, is never read into a model. The body of a webhook and the custom header values of a reverse proxy rule are ordinary settings, kept in state. |
| POST only, no query string, redirects refused | Every request is a POST to `/webapi/<cgi>` with its parameters in the body. The client never follows a redirect, which would send the body, password included, somewhere else. |
| HTTP/1.1 only | The transport allows HTTP/1.1 only. |
| A write whose outcome is unknown is never sent again | The client never repeats a write. The resource reads DSM and decides from what it finds. The only repeat in the code is a shared-folder write DSM answered with code 3328 (busy), and only after a read shows it had no effect. |
| Every write is confirmed by reading DSM back | Creates, updates and deletes read DSM until it shows the change or a budget runs out. |
| Create never adopts | Create reads first and refuses an object that exists; an import is the only way to take one over. When DSM answers a create with its "name taken" code, the object belongs to someone else: it is reported, never saved. DSM allows several scheduled tasks of one name; the provider refuses a taken name there too, so that an apply after lost state does not make a second task that runs the same script. |
| Binding IDs are checked before a change or delete | A resource keeps the id DSM gave its object, such as a uid, gid or UUID. When DSM lists the object with a different one, it was replaced outside Terraform, and the provider refuses to change or delete it. `synology_task_scheduled_script` checks the task's name and type as well, since DSM reuses task ids. A resource that belongs to another object, such as the rules of a shared folder, the members of a group or the roles of a user, records that object's id: when the object is recreated, the resource leaves state with a warning, the next plan creates it on the new one, and an update whose plan predates the replacement is refused. State written before these attributes existed binds them at its next refresh; a plan made without one (`-refresh=false`) leaves them unknown, as every apply writes them. |
| Data-bearing objects are protected by default | `deletion_protection` defaults to true on the resources whose destroy loses data that cannot be made again, and is checked at plan time and again in Delete ([Protection and built-ins](#protection-and-built-ins)). |
| Absence is held while it may be transient | A shared folder, its permissions, NFS rules, quotas and ACLs, or a folder or file inside it, that DSM stops listing while the shared folder may be unavailable stays in state with a warning instead of being forgotten or created again. |
| The configuration decides | The provider does not second-guess a change DSM accepts, also one that affects DSM's built-in objects, the account it signs in with or its own connection. It refuses what DSM cannot do, or would do wrongly or silently; [Protection and built-ins](#protection-and-built-ins) lists what each type refuses. |
| The API list fails closed | A method whose API, version, path or request format does not match what DSM advertises is not sent. |

## Layers

```
main.go                     serves the provider, then signs every session out
internal/provider           schema, ValidateConfig, Configure, registration
internal/service/<family>   resources and data sources
internal/kit                Terraform machinery every service shares
internal/dsm/<family>       one package per DSM API family
internal/dsm                shared reply decoding
internal/client             wire protocol; knows no API family
```

Packages import downwards only, which depguard enforces. The order is a layering, not an import chain: `kit` is shared by every family and imports no internal package but `client`, and each service imports both `kit` and its DSM family package. Two service packages are shared by others and are no family: `settingsgroup`, the engine behind the simple settings resources ([Settings resources](#settings-resources)), and `principal`, what the resources that belong to a user or group share. [DEVELOPMENT.md](../DEVELOPMENT.md#repository-layout) lists every package, the import rules and the naming conventions.

## Provider configuration

The provider block's attributes and their environment variables are on the provider page ([docs/index.md](../docs/index.md)); the variables of the test guard and the recorder are in [DEVELOPMENT.md](../DEVELOPMENT.md#acceptance-tests). A malformed value of any of them is a configuration error.


A value set in the provider block wins over its variable, `false` and an empty set of pins included. An empty string counts as unset, so the variable applies. Trailing line breaks in the password file are trimmed, an empty file is refused, and its mode is not checked. `ValidateConfig` checks the block's own values without the environment and without contacting DSM: the endpoint's shape, the TLS conflicts, each pin's shape and the timeout. `Configure` refuses a value that is not known yet, wholly or in part, anywhere in the block; merges the environment; builds a client without contacting DSM; and hands every resource, data source and action the same `kit.ProviderData`, holding the client (`ResourceData`, `DataSourceData`, `ActionData`). Each `Configure` call builds its own client and `ProviderData`: the API list and the session belong to that client.

Each service package exports a `kit.Family`: the constructors of its resources, data sources and actions. The provider serves the families listed in `provider.go` and implements `ProviderWithActions`.

`provider.New` takes two options for tests: `WithEnv` reads variables through a given function instead of the process environment, and `WithReadBackBudget` replaces every resource's read-back budget. One more exists in the package's tests only: `WithFamily` adds a test-only family, so shared machinery such as the settings helpers and actions is tested through real Terraform runs.

`main.go` serves the provider (`-debug` runs it under a debugger) and, once Terraform stops it, signs every session out with `client.CloseAll` within 1.5 s: Terraform kills the plugin about 2 s after asking it to stop. A session that cannot be ended expires on DSM's idle timer. Release builds stamp the version with `-ldflags "-X main.version=<semver>"`.

## Client

### Transport and TLS

| Setting | Value |
|---|---|
| Endpoint | An `https://` or `http://` origin: no credentials, path, query or fragment; a trailing slash is trimmed. Over `http://` nothing is encrypted, the password included, and the TLS settings below are not used for the connection to DSM. When a request to one gets status 400, or a server does not speak TLS on an `https://` endpoint, the error says that the scheme may be wrong for the port |
| TLS | 1.2 or later, verified against the system roots by default |
| `ca_file` | A PEM bundle that replaces the system roots: a NAS behind a private CA gains nothing from letting every public CA vouch for its name. An unreadable file, or one without PEM certificates, is a configuration error |
| `insecure_skip_verify` | Skips certificate and hostname checks, without a warning: a deliberate opt-in, honoured as set. Conflicts with `ca_file` and `tls_spki_sha256`, from the block or the environment (`client.New` refuses the merged result) |
| `tls_spki_sha256` | Pins: the standard base64 of the SHA-256 hash of a certificate's DER SubjectPublicKeyInfo (`client.SPKIPin`), 32 bytes each, or a configuration error. A `VerifyConnection` callback, which Go runs on every handshake, resumed ones included, accepts the connection only when the leaf certificate's key matches a pin; otherwise the handshake fails with cause `tls-pin`, before any request is written. Without `ca_file`, Go's chain and hostname checks are off and the pin is the only check, which suits DSM's self-signed certificate; with `ca_file`, the chain, the hostname and the pin must all pass. A pin follows the key, not the certificate: a new certificate with the same key keeps its pin |
| Proxy | `HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY` are honoured (Go's default transport settings). The TLS settings also apply to a proxy reached over `https://`, so a pin or `ca_file` meant for DSM refuses such a proxy's own certificate. Over an `http://` endpoint a forward proxy receives every request whole, the password included |
| HTTP version | HTTP/1.1 only. DSM gains nothing from HTTP/2, and Go's HTTP/2 debug output (`GODEBUG=http2debug=2`) would print request headers, `X-SYNO-TOKEN` included |
| Redirects | Never followed. A 3xx becomes an `HTTPError` that says so |
| Timeouts | Each attempt: `timeout`, default 60 s. Dial 10 s, TLS handshake 10 s, TCP keep-alive 30 s, idle connections closed after 30 s, at most 4 idle connections per host |
| Size caps | 32 MiB for a reply; 16 MiB for an upload or a download |

Every request is a POST to `<endpoint>/webapi/<cgi>` with a form body (multipart for an upload), `Accept: application/json` and `User-Agent: terraform-provider-synology/<version>`. With a session, the session id travels as `_sid` in the body and the SynoToken in the `X-SYNO-TOKEN` header; a method marked `SessionCookie` also sends the session id in the `id` cookie. The client records, through `httptrace`, whether the whole request was written. A transport failure before that point is treated as not sent, so a write that failed there is a refusal, not an unknown outcome.

### API list

A `client.Method` describes one Web API method. Each DSM family package declares one for every method it calls.

| Field | Meaning |
|---|---|
| `API`, `Name` | Such as `SYNO.Core.Share` and `set` |
| `Versions` | Versions in order of preference; the first one DSM advertises wins |
| `Format` | `FormatJSON` or `FormatRaw`, which must match DSM's advertised request format |
| `Kind` | `KindRead` may be sent again after a new sign-in; `KindWrite` never is. `KindWrite` is the zero value, so a descriptor that leaves out its kind is guarded and never repeated |
| `NoSession` | The method runs without a sign-in |
| `SessionCodes` | Codes DSM answers a read of the method now and then for a session it otherwise serves, such as Surveillance Station's 105 on its camera APIs. A read answered one is sent once more in a fresh session, without counting as a lost session; `Close` signs the old one out |
| `Codes` | Meanings of the method's own error codes; the client knows the codes every API shares |
| `Checks` | The write guard's rules ([Write guard](#write-guard)) |
| `Settings` | A write to a setting group DSM keeps once; the guard admits it only with `WriteSettings` |
| `SessionCookie` | Also send the session id in the `id` cookie |
| `Timeout` | How long one attempt may take, for a method DSM answers only when long work is done. The provider's `timeout` applies instead when it is longer |
| `KeyedShapes` | Reply objects keyed by ids, which the shape recorder collapses |

The client fetches DSM's API list once per client with a fixed request: `SYNO.API.Info` v1 with `query=all`, as a raw form POST to `query.cgi`, without a session. A failed fetch is not cached. `ReloadAPIs` drops the cached list, so the next call fetches it again, as after a package install in the same run. Resolving a method against the list fails closed, before anything is sent:

| Condition | Error |
|---|---|
| DSM does not list the API | `UnsupportedAPIError` |
| The advertised path is not a bare CGI name (`^[A-Za-z0-9_-]+\.cgi$`) | `UnexpectedReplyError` |
| The advertised request format is neither `JSON` nor empty, or is not the descriptor's | `FormatMismatchError` |
| None of the descriptor's versions is in the advertised range | `UnsupportedAPIError`, with the range |

There is no fallback version. `synology_api_info` reads the same list and needs no credentials, so it also tests the endpoint and the TLS settings.

### Encoding

| Format | Values |
|---|---|
| JSON (DSM advertises `JSON`) | Every value goes through `encoding/json` with HTML escaping off: strings quoted, numbers and booleans literal, lists and objects as JSON text. A `json.RawMessage` is sent as it is once it passes a validity check |
| Raw (no advertised format, as for `SYNO.API.Auth`) | Strings verbatim and integers in decimal; any other type fails to encode |
| Upload fields | Plain text whatever the API's format: strings, `Secret` values, booleans as `true` or `false`, and integers |

The parameter names `api`, `version`, `method`, `_sid` and `SynoToken` are reserved for the client, which refuses a family parameter with one of them; an upload also reserves the field names of its file parts. A `client.Secret` must be a parameter of its own: inside a list or an object it fails to encode rather than being sent as `[redacted]`. An encoding failure is a `RequestError`, and nothing is sent.

`client.Secret` holds a credential behind a pointer. Every `fmt` verb prints `[redacted]`, JSON and text marshalling fail, and only the client package can read the value.

### Envelope and error model

The client decodes a reply in this order:

1. A 3xx is an `HTTPError` marked as a redirect.
2. Another status outside 2xx is a `CrashError` when the body is HTML, otherwise an `HTTPError`.
3. A 2xx HTML page is a `CrashError`.
4. A body that is not an envelope, or an envelope without `success`, is an `UnexpectedReplyError`.
5. `success: false` is an `APIError` with DSM's code, its meaning (the method's table first, then the codes every API shares), and the per-path codes of `error.errors` when that is a list.
6. Data that does not fit the family's type is an `UnexpectedReplyError`.

| Error type | Meaning | `OutcomeUnknown` |
|---|---|---|
| `APIError` | DSM answered `success: false` | True for 100 (unknown error), 106, 107 and 119 (session gone), and 109, 110, 111, 117 and 118 (unstable network or busy system); false for every other code |
| `HTTPError` | A status outside 2xx, or a redirect | True for 5xx; false for 4xx and redirects |
| `CrashError` | HTML where JSON was due: the handler crashed | True |
| `TransportError` | A failure below HTTP, with a fixed cause category | True only when the whole request was written |
| `UnexpectedReplyError` | A reply of the wrong shape | True |
| `UnsupportedAPIError`, `FormatMismatchError` | DSM does not offer the method as described | False |
| `AuthError` | DSM rejected the sign-in | False |
| `SessionLostError` | DSM dropped the session too often in a row | False |
| `ConfigError`, `RequestError` | The client refused to build the request | False |
| `NotSentError` | Wraps a failure before sending: resolving the API or signing in | False |

Code 105 means the session may not make the call. Every method the provider calls with a session needs administrator rights, so on those, unless the method's own table gives 105 a meaning, the error says that the account must be a member of the `administrators` group (`client.CodeNoPermission`). DSM lets an account outside the group sign in, so this is where such an account is found out.

`client.OutcomeUnknown(err)` decides whether a failed write may have taken effect. When it is true, the caller reads DSM and never sends the write again. Every other error is a refusal: DSM, or the client before sending, declined the request.

A `TransportError` keeps a cause category only (`x509-hostname`, `x509-unknown-authority`, `x509-other`, `tls-pin`, `not-tls`, `timeout`, `canceled`, `dns`, `connect`, `reset`, `eof`, `other`), never the underlying error, because Go's `*url.Error` quotes the request URL. An endpoint that fails to parse gets a fixed message, because Go's parse error quotes the input, which may carry credentials.

`client.IsSafe(err)` reports whether an error's message can be shown as it is: the client's own error types, and errors that implement `client.SafeError`, a promise that the text is built from fixed words and object names only. A `NotSentError` counts by its cause. Only the error itself counts, never a foreign error that wraps a safe one, because the wrapper may add text of its own.

`client.Transient(err)` reports whether a failed read may succeed when sent again soon: a timeout or a broken connection, a crashed handler, a 5xx, or a code whose outcome is unknown in the table above. It looks inside a `NotSentError`. A certificate that fails its checks, a server that does not speak TLS and a cancelled call are not transient.

### Sign-in and session

- **Lazy.** `Configure` makes no network call. The first call that needs a session signs in; concurrent callers wait for that one sign-in. Without a username or password, that call fails with a `ConfigError` naming the variables, so `synology_api_info` works without credentials.
- **Auth v7.** `SYNO.API.Auth` `login` v7, raw format, with `account`, `passwd`, `session`, `format=sid` and `enable_syno_token=yes`. The reply's `sid` and `synotoken` become `Secret` values; the `device_id` DSM returns unasked is never kept. A DSM that does not offer v7 is refused with `UnsupportedAPIError`.
- **Session name.** Each client signs in with its own session name, `terraform-provider-synology-<8 hex digits>`, so sessions of parallel Terraform processes never interrupt each other.
- **Rejected sign-in latch.** Codes 400 to 411 and 499 become an `AuthError`, which the client keeps: every later call fails with it without contacting DSM, so a wrong password costs one failed sign-in per configured provider, not one per resource. Other sign-in failures, such as a transport error, are not latched. When a write replaced the password while the sign-in was being refused, one more sign-in with the new one is made.
- **Session loss.** When DSM answers 106, 107 or 119, the client drops that session. A read is sent once more after a new sign-in; a write is not, and its outcome is unknown. A call that gets any other answer ends a run of drops. The fourth drop in a row, after three new sign-ins with no successful call between them, latches a `SessionLostError`, so a session that dies on every call cannot become a sign-in storm. A read answered one of its method's `SessionCodes` is sent once more in a fresh session too, once per call; that renewal is not a drop, so an account that lacks the permission keeps getting the code rather than a latched client. The old session is left to calls still running on it, and `Close` signs it out with the current one.
- **Sign-out.** Clients that signed in are registered process-wide. `client.CloseAll` signs them out in parallel with `SYNO.API.Auth` `logout` v7 and ignores errors.

| Sign-in code | Meaning |
|---|---|
| 400 | No such account, or wrong password |
| 401 | Account disabled |
| 402 | Permission denied |
| 403 | The account requires 2-factor authentication; the provider supports accounts without it only |
| 404 | 2-factor code rejected |
| 405 | App portal incorrect |
| 406 | 2-factor authentication is enforced for the account; exclude it in Control Panel > Security > Account |
| 407 | The IP address is blocked by Auto Block |
| 408, 409, 410 | Password expired and cannot be changed; password expired; password must be changed |
| 411 | Account locked by Account Protection |

### Password confirmation

Some DSM writes, such as root-owned scheduled tasks, need the signed-in account's password confirmed again in the same session. `ConfirmPassword(ctx)` sends `SYNO.Core.User.PasswordConfirm` `auth` v2 with the stored password as a JSON string parameter, `password`, and returns the reply's `SynoConfirmPWToken` as a `Secret`. The family passes it to the following write as its own top-level parameter, `client.ConfirmParam` (`SynoConfirmPWToken`), which encodes as a JSON string; the shape recorder keeps its name only.

- It is a read to the client: it changes nothing, is not guarded, and is sent once more after a new sign-in. It needs a session like any call.
- The token is never cached or kept: call it right before each write that needs one.
- DSM answers a wrong password with 3121 and keeps the session (seen live; not pinned, because recording it would send a wrong password on every run). Any answer of the confirmation but a transient one counts as a refusal and is latched: every later confirmation by that client returns it without asking DSM, so a run costs at most one failed confirmation. A transient answer (`client.Transient`) is not kept, and neither is a failed sign-in before the confirmation (also when DSM ended the session and the confirmation signs in again), so the next write that needs one asks DSM again; a sign-in DSM rejects for its credentials stays latched by the session ([Sign-in and session](#sign-in-and-session)). Other calls are not affected.
- When a write changes the password of the account the provider signs in with (`dsm/user`), the client takes over the new one (`Client.AdoptPassword`) for later sign-ins and confirmations, and a refusal latched for the old one no longer applies. Clients of other provider configurations for the same account are not told.
- DSM 7.4.1 accepts the password in plain text inside the TLS body (recorded); its UI encrypts the field with `SYNO.API.Encryption`, which protects plain-HTTP pages and is not reproduced.

### Write guard

When `WritePrefix` is set (`SYNOLOGY_ACC_WRITE_PREFIX`; acceptance tests set `tfacc-`), the client refuses every write whose descriptor's checks do not all pass. It checks before resolving the method, so a refused write is never sent. Reads are never guarded.

A descriptor's `Checks` are a list of `client.Check` rules, one way to say every case:

| Field | Meaning |
|---|---|
| `Param` | The top-level parameter |
| `At` | A selector inside the parameter's value: dot-separated object keys, where `key[]` or `[]` steps into every item of a list, such as `[]`, `[].name`, `entry.description`, `rules[].path` or `tasks[].id`. Empty selects the value itself |
| `Is` | What every selected value must be (below) |
| `Depth` | For paths, the minimum number of segments counted from the shared folder, which is the first: 1 admits the shared folder itself, 2 only what lies inside it. Zero means 1 |
| `Scope` | For ids, the scope they were seen in; the method's API when empty |
| `Class` | For allow-listed names, the allow-list |
| `Optional` | A missing parameter, a selection that matches nothing, a key missing from an item and empty strings pass; whatever is there is checked |

| `Is` | Every selected value must be |
|---|---|
| `IsName` | A name starting with the prefix |
| `IsNASPath` | A NAS path: absolute and clean, without a backslash or NUL, `Depth` segments or more, in a shared folder whose name has the prefix |
| `IsRealPath` | A path on a volume, `/volumeN/<share>/...`, clean, `Depth` segments or more below the volume, in a shared folder whose name has the prefix |
| `IsLeaf` | One file or folder name: not empty, `.` or `..`, without a slash, backslash or NUL |
| `IsSeenID` | An id the client registered with `SeeID(scope, id, name)` for an object whose name has the prefix. The family packages register every object they read, and every object a write reply names |
| `IsAllowed` | A name in `WriteAllow[Class]` (`SYNOLOGY_ACC_WRITE_ALLOW`, such as `image=busybox,hello-world;package=PDFViewer`). The class `everyone_app` holds the applications whose `everyone` rule may be written; `default_certificate` holds the id of the certificate that only the tests' own restore may make the default again. An entry also admits the name with a tag (`busybox` admits `busybox:1.36`; `alpine:3.20` admits that tag only); a further `:`, `/` or `@` never matches. Without the variable, nothing is allowed |
| `IsDocAddress` | An IP address, or a CIDR prefix wholly inside, one of the documentation ranges `192.0.2.0/24`, `198.51.100.0/24`, `203.0.113.0/24` and `2001:db8::/32` |

The guard JSON-encodes the parameter (a `json.RawMessage` as it is) and walks the selector. A selected string is checked as it is, a number in decimal, so numeric ids match the decimal ids `SeeID` keeps. It refuses, unless the check is optional, a missing parameter, a selection that matches nothing, an item that lacks the selected key and a null; and always a step into a value of the wrong kind, a list, object or boolean where a value is due, and a parameter it cannot encode, such as a `Secret`. Refusals name the parameter, the selector and the offending value, never a secret; the refusal of an id it did not see names the parameter and selector only, never the id, which may be a bearer secret, such as a sharing link's.

A `Settings` write is admitted only with `WriteSettings` (`SYNOLOGY_ACC_WRITE_SETTINGS=1`), and its checks run too, so a setting that names a shared folder still has to name a `tfacc-` one. The guard fails closed: a write that is not a settings write needs at least one check that is neither optional nor `IsLeaf`, which identifies the object it changes.

| Family | Method | Checks |
|---|---|---|
| Group, user, shared folder | `create`, `set`; permission `set` | `name` is a name |
| Group, shared folder | `delete` | `name`, `[]`: names |
| User | `delete` | `name` is a name |
| File Station | `CreateFolder.create` | `folder_path`, `[]`: NAS paths, depth 1; `name`, `[]`: leaves |
| File Station | `Upload.upload` | `path`: a NAS path, depth 1 |
| File Station | `Delete.delete` | `path`, `[]`: NAS paths, depth 2 |
| Container Manager | `create` | `name` is a name; `share_path` a NAS path, depth 2 |
| Container Manager | `update`, `build`, `start`, `stop`, `delete` | `id` is a seen id, seen on a project whose name and shared folder both have the prefix |

Every other family's checks are in its section under [DSM families](#dsm-families), in the method tables' guard column. Names DSM or a publisher chooses, which cannot carry the prefix, are allow-listed: Docker images (`image`) and packages (`package`). Settings writes are `Settings: true`, with optional checks for any name, path or address they carry. Writes keyed by DSM's ids (iSCSI, scheduled tasks, certificates, reverse proxy rules, sharing links, ACL and permission-report tasks) check a seen id, which the family registers from its list reads, under a scope of its own where the id is not the API's own object.

The checks see only what a request carries, so a write that changes objects it does not name needs the family's help. `Network.set` takes the complete member list, so DSM disconnects every member it leaves out: `dsmcontainer.SetNetworkContainers` reads the members first, only while the guard is on (`Client.WriteGuarded`), and refuses a set that would disconnect a container without the prefix (`client.Client.WriteAdmitsName`, a read-only query of the guard for objects a request changes without naming). `client.CheckWrite` runs the guard on a request without sending it. `dsm/indexing.SetFolders` runs it on what it sends first (so a refusal of the write itself keeps the guard's reason), then, only while the guard is on, reads DSM's list and runs it on the folders the whole-list write would drop; that refusal carries the guard's reason too. The acceptance sweep of Docker networks disconnects only `tfacc-` containers and reports a network that has others.

### Upload and download

`CallUploadFiles` sends `client.FilePart` values (form field, file name, content) as a multipart POST: `api`, `version`, `method` and `_sid` first, then the parameters as plain text in name order, then the file parts in the order given. Certificate import sends `id` and `desc`, then the file parts `key`, `cert` and `inter_cert`. `CallUpload` is the one-file case, the part named `file`, as File Station takes it. An upload must be a write that needs a session; each field name must be set, unique, unreserved and not also a parameter; each file name one path segment; and the content at most 16 MiB in all. It is guarded and never sent twice. An upload DSM refused stored nothing of the provider's; one that worked, or whose outcome is unknown, is decided by reading the file back ([File content](#file-content)).

`CallDownload` returns a file's bytes up to a limit. It decides what DSM sent from the response headers, never from the body, because a file may itself look like an envelope:

| Reply | Result |
|---|---|
| 2xx with `Content-Disposition: attachment` | The file |
| 2xx HTML | `CrashError` |
| 2xx neither an attachment nor `application/json` | `UnexpectedReplyError` |
| 404 | `HTTPError` |
| Anything else | Decoded as any reply: the `APIError` an envelope carries, or an `HTTPError` or `CrashError`; a success envelope is an `UnexpectedReplyError` |

A download is a read, so it is sent once more after a new sign-in.

### Reply-shape recorder

When `ShapeDir` is set (`SYNOLOGY_RECORD_SHAPES`), the client writes the structure of every exchange to a file: the request's parameter names, the HTTP status, and the reply with every value replaced by its JSON type. The only values kept are the HTTP status and DSM's numeric error code. For a download it adds the reply's media type and whether it was an attachment, and records a file's length type only, never its content.

A method's `KeyedShapes` names objects in its reply whose keys are ids or names rather than fields, such as `SYNO.Docker.Project` `list`, keyed by project id: each is recorded as one key, `*`, holding the merge of its values, so recordings compare across runs and keep no ids. A method's `KeyedParams` says the same of its request: its parameter names are ids, such as one filter per event type in `SYNO.SurveillanceStation.Notification.Filter` `Set`, and are recorded as the one name `*`.

Files are named `<api>.<method>.v<version>.<outcome>.json`, where the outcome is `ok`, `err-<code>`, `err` (no code), `file` (a downloaded file) or `http-<status>`, so a failed call never overwrites the recording of a successful one. A later exchange with the same outcome is merged in: object keys from both, an object that is null in another reply marked with the key `?`, differing types joined as `number|string`, and any other mix recorded as `mixed`. The directory is created owner-only and files are written owner-read-write. Object keys are kept, and some DSM replies use names as keys, so recordings are reviewed before they are shared.

## DSM families

### Method-descriptor pattern

Each family package has three parts:

- `methods.go` declares a `client.Method` for every method the family calls (`MethodList`, `MethodCreate`, ...), the codes it relies on as constants (`CodeNotFound`, `CodeExists`, ...), a map from code to meaning that the descriptors carry, and `Methods`, the list of all its descriptors. The comment above the descriptors states the wire facts the code relies on.
- `<family>.go` holds the model, a struct whose fields are pointers (nil when DSM did not return the field), and the reads: `List`, `Find` and `Names`.
- `write.go` holds one function per write, which builds the complete request; a family with only a few writes keeps them in `<family>.go`.

### Decoding rules

| Rule | Where |
|---|---|
| Fields are read leniently: absent, `null` or of an unexpected type reads as nil, so a field the provider only reports never fails a call | `dsm.Object`: `String`; `Bool` accepts `true`/`false`, `0`/`1` and the strings `true`, `false`, `yes`, `no`; `Int` accepts a JSON integer or a string holding one |
| Binding IDs are strict: an object listed without its gid, uid or UUID fails the read with an `UnexpectedReplyError` | `group.Find`, `user.Find`, `share.Find` |
| Lists are complete: the array must be there and hold as many items as the reply's `total`. Absence is decided only from a complete list. Group, user and permission lists ask for every item (`offset` 0, `limit` -1) | `dsm.DecodeList`; the permission list checks its own `total` |
| A reply whose data is a bare array of objects, without a total, must have the array: absent or `null` data is an error, not an empty list | `dsm.DecodeArray` |
| A reply whose data is an object keyed by id must have the object, and each value must be an object whose id field (a string, or an integer in decimal) equals its key | `dsm.DecodeKeyed`; `container.List` |
| Permission rows are strict: each has a name, all three access flags, at most one of them set, and a readable `is_custom`; names are unique | `share.ReadPermissions` |
| `getinfo` for one path returns exactly one entry, for that path | `filestation.Stat` |

### APIs and versions

| API | Path | DSM 7.4.1 versions | Request format | Provider uses |
|---|---|---|---|---|
| `SYNO.API.Info` | `query.cgi` | 1 | raw | 1 |
| `SYNO.API.Auth` | `entry.cgi` | 1-7 | raw | 7 |
| `SYNO.Core.Group` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.User` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Share` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Share.Permission` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Group.Member` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.User.PasswordExpiry` | `entry.cgi` | 1 | JSON | 1 (`get` only) |
| `SYNO.Core.User.PasswordPolicy`, `.UsernamePolicy` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.ActionPriv`, `.ActionPriv.Role` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.AppPriv.App` | `entry.cgi` | 1-3 | JSON | 3 (v1 does not offer `list`; v2 lacks `grant_by_default`) |
| `SYNO.Core.AppPriv.Rule` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.BandwidthControl` | `entry.cgi` | 1-2 | JSON | `get` 2, `set` 1, as DSM's UI |
| `SYNO.Core.BandwidthControl.Protocol` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Share.Snapshot` | `entry.cgi` | 1-2 | JSON | 2 (`list`), 1 (`get_share_conf`) |
| `SYNO.Core.RecycleBin` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Share.PermissionReport` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.FileServ.NFS.SharePrivilege` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Quota` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.ACL` | `entry.cgi` | 1-2 | JSON | 1 (`get` v2 answers 103) |
| `SYNO.Core.Storage.Volume`, `.Pool`, `.Disk` | `entry.cgi` | 1 | JSON | 1 (`list` only) |
| `SYNO.Storage.CGI.Storage`, `.BtrfsDedupe` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Network.Interface`, `.OVS` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Network.Ethernet`, `.Bond` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.ISCSI.LUN`, `.Target` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.FileStation.List`, `.CreateFolder`, `.Download`, `.Delete`, `.MD5`, `.DirSize`, `.Rename` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.FileStation.Upload` | `entry.cgi` | 2-3 | JSON | 2 |
| `SYNO.FileStation.CheckPermission`, `.CopyMove`, `.Sharing` | `entry.cgi` | 1-3 | JSON | 3 |
| `SYNO.FileStation.Mount`, `.Mount.List` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Docker.Project`, `.Network`, `.Container`, `.Image` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Docker.Registry` | `entry.cgi` | 1-2 | JSON | 1 (`get` v2 answers 103) |
| `SYNO.SurveillanceStation.Camera` | `entry.cgi` | 1-9 | JSON | 9; 8 for `GetInfo` |
| `SYNO.SurveillanceStation.Info` | `entry.cgi` | 1-8 | JSON | 8 |
| `SYNO.SurveillanceStation.TimeLapse` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.SurveillanceStation.Notification.Filter` | `entry.cgi` | 1-2 | JSON | 1 |
| `SYNO.SurveillanceStation.License` | `entry.cgi` | 1-2 | JSON | 1 |
| `SYNO.Entry.Request.Polling` | `entry.cgi` | 1 | JSON | 1 (`list` only, for image pull tasks) |
| `SYNO.Core.TaskScheduler`, `.TaskScheduler.Root` | `entry.cgi` | 1-4 | JSON | `list` 3; `get`, `create`, `set` 4; `delete`, `run` 2; `get_history_status_list` 1 |
| `SYNO.Core.EventScheduler`, `.EventScheduler.Root` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Package` | `entry.cgi` | 1-2 | JSON | `list` 2; `get_queue`, `feasibility_check` 1 |
| `SYNO.Core.Package.Server` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.Package.Installation` | `entry.cgi` | 1-2 | JSON | `check` 2; `get_queue`, `install`, `status` 1 |
| `SYNO.Core.Package.Control`, `.Uninstallation`, `.Setting` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Package.Eula` | `entry.cgi` | 1-2 | JSON | 1 (v2 answers 103) |
| `SYNO.Core.Certificate`, `.CRT`, `.Service` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.AppPortal` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.AppPortal.ReverseProxy`, `.AccessControl`, `.Config` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Web.DSM` | `entry.cgi` | 1-2 | JSON | 2 (`get` only) |
| `SYNO.Core.Web.DSM.External` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.DDNS.ExtIP` | `entry.cgi` | 1-2 | JSON | 2, else 1 |
| `SYNO.Core.DDNS.Ethernet` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.FileServ.SMB`, `.NFS`, `.FTP` | `entry.cgi` | 1-3 | JSON | 3 |
| `SYNO.Core.FileServ.AFP` | `entry.cgi` | 1-2 | JSON | 1, as DSM's UI |
| `SYNO.Core.FileServ.FTP.ChrootUser` | `entry.cgi` | 2 | JSON | 2 |
| `SYNO.Core.FileServ.NFS.AdvancedSetting`, `.FTP.SFTP`, `.FTP.Security`, `.Rsync.Account`, `.ServiceDiscovery`, `.ServiceDiscovery.WSTransfer`, `.SMB.MSDFS`, `.ReflinkCopy` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Backup.Service.NetworkBackup`, `SYNO.Core.SyslogClient.FileTransfer`, `SYNO.Core.TFTP` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Security.Firewall`, `.Firewall.Conf`, `.Firewall.Profile`, `.Firewall.Adapter`, `.Firewall.Geoip`, `.AutoBlock`, `.AutoBlock.Rules` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Security.DoS` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.Service` | `entry.cgi` | 1-3 | JSON | 3 |
| `SYNO.Core.Service.PortInfo`, `SYNO.Core.SmartBlock`, `SYNO.Core.SecurityScan.Conf`, `SYNO.SecurityAdvisor.Conf`, `.Conf.Checklist`, `.Conf.Checklist.Alert`, `SYNO.Core.SNMP` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Terminal` | `entry.cgi` | 1-3 | JSON | 3 |
| `SYNO.Core.Region.NTP` | `entry.cgi` | 1-3 | JSON | `get` 2, `set` 3, `listzone` 1 |
| `SYNO.Core.Region.NTP.DateTimeFormat`, `.NTP.Server`, `.Language` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Notification.Mail.Conf`, `.Push.Webhook.Provider`, `.Advance.FilterSettings` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.Notification.Advance.FilterSettings.Template`, `.Advance.Variables` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Hardware.PowerRecovery`, `.Hibernation`, `.FanSpeed`, `.Led.Brightness` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.MediaIndexing.IndexFolder`, `.Scheduler`, `.ThumbnailQuality` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Finder.FileIndexing.Folder`, `SYNO.Finder.Settings` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.ResourceMonitor.Setting`, `.EventRule` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.SupportService.Setting` | `entry.cgi` | 1-2 | JSON | 1 (`get` v2 answers 103) |
| `SYNO.Core.SupportForm.Service`, `SYNO.Core.DataCollect` | `entry.cgi` | 1 | JSON | 1 |
| `SYNO.Core.Upgrade.Setting` | `entry.cgi` | 1-4 | JSON | 4, as DSM's UI (v1 answers other keys) |
| `SYNO.Backup.Config.AutoBackup` | `entry.cgi` | 1-2 | JSON | 1 (`get` v2 answers 103) |
| `SYNO.Core.User.PasswordConfirm` | `entry.cgi` | 1-2 | JSON | 2 |
| `SYNO.Core.System` | `entry.cgi` | 1-3 | JSON | 1 |

The DSM 7.4.1 versions are the range DSM advertises. The `SYNO.Docker.*`, `SYNO.Finder.*` and `SYNO.SurveillanceStation.*` APIs are advertised only while Container Manager, Universal Search and Surveillance Station are installed.

### Group: `SYNO.Core.Group`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `list` | `offset` 0, `limit` -1, `type` `local` | `groups` with name and description, no gid; `total` | |
| `get` | `name`: JSON array of names | `groups` with gid; an `errors` entry `{code, name}` for each unknown name | |
| `create` | `name`, `description` | `{gid, name}` | `name` |
| `set` | `name`, `description` | `{gid, name}` | `name` |
| `delete` | `name`: JSON array | `{}` | `name`, each item |
| `Member list` | `group`, `ingroup` true, `offset` 0, `limit` -1 | `users` `{name, uid, description}`, `total`; every user for `users` | |
| `Member change` | `group`, `add_member`, `remove_member`: JSON arrays of names | `{}`, after DSM acted | `group` a name; each `add_member` and `remove_member` a name (optional) |

| Code | Meaning |
|---|---|
| 3202 | `Member list` while DSM applies another change to local accounts, such as a user created in parallel; the list is asked again for about 30 s (seen once live; the retry is exercised against the fake only). A 3202 on `Member change` is a refusal |
| 3205 | No such group: answers `set`, `delete`, `Member list` and `Member change` |
| 3206 | The name is taken: answers `create` |

`List` makes one `list` call and one `get` for all names. `Find` decides absence from the list alone, then reads the gid with `get`. `Member change` is synchronous: a `list` right after shows the change. It answers success for a name that is no user, and for removing a user who is not a member, and changes nothing for either, so the provider checks every name against the user list before sending. User, group and group-member writes hold one in-process lock per client (`user.AccountsLock`), because DSM refuses a user create that overlaps another with 3112.

### User: `SYNO.Core.User`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `list` | `offset` 0, `limit` -1, `additional` `uid`, `description`, `email`, `expired`, `passwd_never_expire`, `2fa_status` | `users`, `total` | |
| `get` | `name` (string), `additional` `description`, `email`, `expired`, `cannot_chg_passwd`, `passwd_never_expire`, `password_last_change`, `is_password_pending`, `member_of` | `users`: one, with `name` and `uid` | |
| `create` | `name`, `password`, `description`, `email`; `expired`, `cannot_chg_passwd`, `passwd_never_expire` when configured | `{name, uid}` | `name` |
| `set` | `name`, `description`, `email`; `password` only when it changes; the three account settings when configured | `{name, uid, password_last_change}` | `name` |
| `delete` | `name`: JSON string | `{errors: [...]}`, also when the delete worked; a missing user answers 3101 | `name` |
| `PasswordExpiry get` | none | `password_expire_enable` and its dependent fields | |

| Code | Meaning |
|---|---|
| 3101 | No such user: answers `delete` |
| 3106 | No such user: answers `set` and `get`; `get` answers it also when `additional` asks for `uid` or `2fa_status` |
| 3107 | The name is taken: answers `create` |
| 3112 | `create` while DSM applies another change to local accounts (two creates in parallel); DSM did not act |

Every value is JSON text, and the password is a JSON string. Because `delete` answers with an `errors` list either way, only the list decides whether it worked. DSM's built-in groups are `administrators`, `users` and `http`, and its built-in users `admin` and `guest`; the provider treats them like any other. Whether DSM applies a `Member change` on `users`, which holds every local user, has not been seen.

`expired` is `normal`, `now` (disabled) or a date `Y/n/j` without leading zeros (`2027/1/5`); the resource reads it as `disabled` and `expiration_date` (`YYYY-MM-DD`). `get` matches the name case-insensitively, so its reply is used only when its `name` equals the user's exactly; absence is decided by `list` alone. A read of a user is one `list` and one `get`. `synology_user` sends an account setting only while it is configured, and writes nothing when DSM already shows the configured values; `ValidateConfig` refuses `disabled = true` with a date, and `ModifyPlan` plans the unset one of `disabled` and `expiration_date` from the set one.

### Password policy: `SYNO.Core.User.PasswordPolicy`, `.UsernamePolicy`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `PasswordPolicy get` | none | `enable_reset_passwd_by_email`, `password_must_change`, `strong_password` | |
| `PasswordPolicy set` | `strong_password` only | `{}` | settings |
| `UsernamePolicy list` | none | a bare array of names | |

| Code | Meaning |
|---|---|
| 4203 | `strong_password` neither `{}` nor complete; nothing changes |

`strong_password` is `{}` while strength rules are off; otherwise `set` wants all nine keys (`exclude_username`, `mixed_case`, `included_numeric_char`, `included_special_char`, `exclude_common_password`, `min_length_enable`, `min_length`, `exclude_history`, `history_num`). A DSM that never had `exclude_common_password` and `exclude_history` written leaves them out of `get`; the provider reads them as false. `set` keeps the top-level keys it is not sent. The UI's `set_all_mustchgpwd`, which makes every account change its password, the provider's included, is never sent. The family package is `accountpolicy`.

### Delegated roles: `SYNO.Core.ActionPriv`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `Role list` | none | `roles` `{priv_id, title, desc}`: `local_account`, `directory_account`, `shared_folder`, `login`, `system_monitoring`, `service` | |
| `get` | `type` `user` or `group`, `name`: JSON array | `privileges` `{priv_id, state}`; `full` for a role every named principal holds | |
| `set` | `type`, `name` (JSON array), `add_roles`, `delete_roles` | no data, after DSM acted | each `name` |

| Code | Meaning |
|---|---|
| 2 | `get` with `name` as a string |
| 3 | `get` of a principal DSM does not have (`errors` is a string); not decisive, absence comes from the user or group list |
| 4 | `set` of a principal DSM does not have |
| 5 | Too many delegated principals |

`set` needs no password confirmation, although DSM's UI asks for one. It stores any `priv_id` it is sent, also one `Role list` does not have, and `get` lists it. DSM drops a principal's roles when it is deleted; a principal created again under the name has none. Writes hold an in-process lock per client.

### Application privileges: `SYNO.Core.AppPriv`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `App list` v3 | `offset` 0, `limit` -1 | `applications` `{app_id, name, grant_by_default, grant_type, isInternal, service_type, supportIP}`, `total` | |
| `Rule list` | `app_id` | `rules` `{entity_type, entity_name, app_id, allow_ip, deny_ip}`, no total; `[]` for an unknown application | |
| `Rule set` | `rules`: JSON array of rules | no data | each `rules[].entity_name` a name |
| `Rule set` of the `everyone` rule | `rules`: that one rule | no data | each `rules[].app_id` in the class `everyone_app` |
| `Rule delete` | `rules` `{entity_type, entity_name, app_id}` | no data | each `rules[].entity_name` a name |

| Code | Meaning |
|---|---|
| 3400 | `Rule set` naming a user or group DSM does not have; nothing is stored |
| 3405 | `Rule set` of a rule without any address |
| 3401 | `Rule get` of a principal DSM does not have (the provider does not call `get`) |

`set` merges by `(entity_type, entity_name, app_id)`. Allow is `allow_ip ["0.0.0.0"]`, `deny_ip []`; deny the reverse; other entries are addresses or networks (`192.0.2.0/255.255.255.0`). `set` stores IPv6 entries in RFC 5952 form (lower case, shortened, also under a prefix, keeping host bits under the prefix: `2001:DB8:2:0:0:0:0:7/48` reads back as `2001:db8:2::7/48`), an IPv4-mapped IPv6 address as IPv4, and IPv4 entries, masks and host bits under a mask as sent; the resource takes addresses only in that form, since another would never read back. `set` stores a rule for an `app_id` DSM does not have. DSM drops a principal's rules when it is deleted. The default privilege is the `everyone` rule: the resource writes it only when `everyone` is set, by a call of its own (`SetEveryone`), and never deletes it. Writes follow a plan: rules that deny or restrict first, then removals, then rules that allow from everywhere; the `everyone` rule goes first when it denies everyone or stops allowing everyone, and last otherwise, so that nobody gets more access in between. Each call is confirmed before the next. Writes take an in-process lock per client and application.

### Speed limits: `SYNO.Core.BandwidthControl`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `get` v2 | `name`, `owner_type` `local_user` or `local_group` | `bandwidths`: one row per service (`FileStation`, `FTP`, `NetworkBackup`): `name`, `owner_type`, `protocol`, `protocol_ui`, `policy`, `upload_limit_1`, `download_limit_1`, `upload_limit_2`, `download_limit_2`, `schedule_plan`; for users also `upload_result`, `download_result` | |
| `set` v1 | `bandwidths`: rows with the nine keys | `results`: one boolean per row | each `bandwidths[].name` a name |
| `Protocol get` | `protocol` | `{protocol, policy, schedule_plan}` | |
| `Protocol set` | `protocol`, `policy`, `schedule_plan` | no data | settings |

| Code | Meaning |
|---|---|
| 5300 | `Protocol set` with a policy or a schedule plan DSM does not take |
| 5301 | `get` of a principal DSM does not have (`errors` is an object) |

`policy` is `notexist` until a limit was ever set, then `disabled`, `enabled` or `scheduled`; a `set` with `notexist` stores `disabled`, so a row never returns to `notexist`. `set` answers success with a `false` result for a row it did not store (an unknown principal or policy, a missing key): the provider treats that as a refusal (`speedlimit.RowRefusedError`). A negative limit crashes the handler (HTTP 502), so the provider refuses one at plan time. DSM stores a File Station limit of 1 to 9 KB/s, which its dialog refuses. Every `set` holds an in-process lock per client, because two sets in parallel can lose one. Limits are KB/s, 0 for none. `Protocol get` answers any name, so only the three services `get` lists are accepted. DSM drops a principal's rows when it is deleted.

### Shared folder: `SYNO.Core.Share`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `list` | `shareType` `all`, `additional`: the resource sends `hidden`, `recyclebin`, `advance_setting`, `share_quota`, `enable_share_cow`, `enable_share_compress`, `is_share_moving`; the data sources add `encryption`, `is_aclmode`, `is_missing_share`, `is_offline_share`, `is_cold_storage_share`, `load_worm_attr` and the `include_missing_share`, `include_offline_share`, `include_cold_storage_share`, `include_worm_share` keys | `shares` with `name`, `vol_path`, `desc`, `uuid`, and per key: `hidden`; `enable_recycle_bin`, `recycle_bin_admin_only`; `hide_unreadable`; `quota_value` (MB), `share_quota_used` (MB, a float), `share_quota_status`; `enable_share_cow`; `enable_share_compress`; `encryption`; `is_aclmode`; the `is_*` flags; `is_applying_settings` and `task_id`; `worm_subvol_mode`; `total` | |
| `create` | `name`, `shareinfo` `{name, vol_path, desc, hidden, enable_recycle_bin, recycle_bin_admin_only}`, plus `hide_unreadable`, `enable_share_cow`, `enable_share_compress` and `share_quota` when configured | `{name}` | `name` |
| `set` | as `create`; the optional keys only when they change | `{name}`, plus `task_id` when it carries `enable_share_cow` or `enable_share_compress` | `name` |
| `delete` | `name`: JSON array | no data | `name`, each item |

| Code | Meaning |
|---|---|
| 402 | No such shared folder: answers `set`, `delete` and the permission methods |
| 403 | `set` without `vol_path` |
| 3300 | A write DSM refuses, such as a description over 64 characters; never repeated |
| 3301 | The name is taken: answers `create` |
| 3328 | Another shared-folder operation is running; DSM did not act |

Every `create` and `set` carries every managed setting, and `shareinfo.name` comes from the same variable as the guarded `name`. Shared-folder writes are serialised per client by an in-process lock (`dsm.Serialize`), because DSM refuses overlapping shared-folder operations. A write answered with 3328 is sent again up to four times, after waits of 1, 2, 4 and 8 s, each time only after a read shows it had no effect; if the read shows the effect or fails, the busy error goes to the caller, which reconciles by reading. Code 3328 has no pinned reply shape, so its handling is exercised only against the fake.

`hide_unreadable`, `copy_on_write`, `compression` and `quota_mb` are sent only when configured; a change of copy-on-write or compression runs as a background task, which the update waits for until the list shows the setting with no task running, within `timeouts.update` (10 minutes by default). Planning a new shared folder, or a change of a setting the volume decides, reads the volumes with `SYNO.Core.Storage.Volume` `list` ([Storage](#storage-synocorestorage-read-only)) and refuses a volume DSM does not have, one that is read-only, crashed or not `normal`, turning on a btrfs-only setting (`copy_on_write`, `compression`, a `quota_mb` above 0) on another file system, compression on a volume whose `volume_attribute` is not `generic`, and a quota the volume cannot take. Only a setting the plan changes is judged; a value unknown at plan time is checked once it is known. On another file system, a create leaves out a btrfs-only setting that is off, since DSM may not report it there, and state keeps the configured value. Compression turned on for a shared folder whose copy-on-write is off is refused at plan time. An update sends `hide_unreadable`, `copy_on_write`, `compression` and `quota_mb` only when the configuration sets them and DSM shows another value; a setting left out is never written back, also when DSM changed it after the last refresh (a saved plan applied later, or `-refresh=false`), and state keeps the planned value until the next refresh shows DSM's.

### Shared-folder permissions: `SYNO.Core.Share.Permission`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `list` | `name`, `offset` 0, `limit` -1, `action` `enum`, `user_group_type` `local_user` or `local_group` | `items`, one row per local principal of that type: `name`, `is_readonly`, `is_writable`, `is_deny`, `is_admin`, `is_custom`; `total` | |
| `set` | `name`, `user_group_type`, `permissions`: rows of the same shape | no data | `name` |

| Code | Meaning |
|---|---|
| 402 | No such shared folder |
| 3300 | DSM refused the permissions, for example for a principal it does not have |

The provider names four access levels: none (no explicit permission; the principal gets what its groups grant), `read_only`, `read_write` and `deny`. A row with `is_custom` set fails the read with a `CustomPermissionError`: a custom permission is an access-control entry the three flags cannot express, and writing over it would destroy it unseen. `is_admin` is informational.

Writes follow a plan (`PlanPermissions`). Every change that lowers access, for both principal types, comes before every change that raises it, so no principal ever holds more access than either policy grants. A principal type whose policy does not change gets no write. Each `set` sends only the rows whose access changes, each exactly as DSM listed it with only its three access flags replaced. A configured principal that DSM does not list is refused before sending.

Permission writes on one shared folder hold a lock across provider processes for the whole read, plan, write and read-back (`LockPermissionsAcross`, through `dsm.SerializeAcross`):

| Part | Behaviour |
|---|---|
| Lock file | `terraform-provider-synology/locks/<hash>.lock` in the user's cache directory (`os.UserCacheDir`: `%LocalAppData%` on Windows, `$XDG_CACHE_HOME` or `~/.cache` on Linux, `~/Library/Caches` on macOS), or in the temporary directory when the user has none. The name is the SHA-256 of the endpoint and the key `SYNO.Core.Share.Permission/<folder>`, both lower-cased, so it reveals neither. The directory is created owner-only and the file owner read-write; the file is never removed, since removing it could let two processes lock two different files of one name. When the directory cannot be created, or the file can never be opened there (no permission, a read-only file system, or a file where a directory should be), the lock is taken on the same file name in the user's own directory under the temporary directory (`os.TempDir`): `terraform-provider-synology-<user id>/locks`, or `terraform-provider-synology/locks` on Windows, where that directory is the user's already. Every process of the user whose cache directory is unusable falls back to the same file. Because the name can be guessed, a directory there that another user owns or can write to is refused. A lock that is held is waited for, and an open error that may pass (too many open files, a file another program has open without sharing) is returned: either may come while another process holds the file, so neither falls back |
| Lock | An exclusive lock the kernel holds on the open file: `LockFileEx` on Windows, `flock` on Linux, macOS, the BSDs and Solaris (golang.org/x/sys). Each acquisition opens its own handle, so two handles exclude each other within a process as across processes. The kernel releases it when the handle closes or the process ends, however it ends, so a crashed run leaves no stale lock |
| Order | The file lock first, then the in-process lock `dsm.Serialize` takes for the same key; released in reverse order, on every path, by a deferred unlock that may run more than once |
| Waiting | Non-blocking attempts, 25 ms apart and doubling to 500 ms, until the lock is free or the operation's context ends. A run waits as long as another holds the lock |
| Errors | A directory or file that cannot be created or opened, or a wait that ends with the context, is a `dsm.LockError`, a safe error naming the lock file and the folder; the write is not sent. When the cache directory is unusable and the fallback fails too, the fallback's error is returned; it names the lock path in the temporary directory, not the cache directory that failed first. On a system with neither lock (none Terraform is built for), every permission write fails the same way |
| Scope | Terraform runs of one user on one machine that name DSM by the same endpoint. Other machines, other users, and another endpoint for the same DSM, such as its IP address, are not covered; the update check that DSM's permissions still match the plan's prior state catches most of those |

`list` with `with_inherit` true adds `inherit` to each row: a user's effective access (`rw`, `ro`, `-`); every group reads `-`, whatever its access. The `synology_share_permissions` data source maps a user's to `read_write`, `read_only` and `none` and leaves a group's null, and reports custom permissions instead of refusing them.

### Snapshots, recycle bin and permission report

The `share` family also reads a shared folder's snapshots, empties its recycle bin and writes permission reports.

| API, method | Parameters | Answer | Guard |
|---|---|---|---|
| `SYNO.Core.Share.Snapshot` `list` v2 | `name`, `offset` 0, `limit` -1, `filter` `{attr: ["!hide==true"]}`, `additional` `desc`, `lock`, `schedule_snapshot` | `{snapshots: [{time, desc, lock, schedule_snapshot}], total}`; `time` is the snapshot's name, such as `GMT+02-2026.12.05-22.54.37`; `total` counts the filtered items (two visible snapshots, filter `hide==true`: `{snapshots: [], total: 0}`), so `DecodeList`'s check holds with the `!hide==true` filter | |
| `SYNO.Core.Share.Snapshot` `get_share_conf` v1 | `sharesnapinfo` `snapshot_local_time_format`, `enable_snapshot_browsing` | Both flags | |
| `SYNO.Core.RecycleBin` `start` | `id`: a shared folder's name | `{is_cleaning}` | `id` is a name; without `id` DSM empties every recycle bin, so the family never builds it |
| `SYNO.Core.RecycleBin` `get` | none | `{is_cleaning}`, for every cleanup DSM runs | |
| `SYNO.Core.Share.PermissionReport` `export` | `folders`: paths on the volume ending in `/*` (whole tree) or `/`; `save_path`: the folder's path on the volume, as DSM's folder chooser gives it | `{task_id, bg_taskid}`, whatever the paths; 5-minute per-attempt timeout | `save_path` and each `folders` item a real path in a prefixed shared folder |
| `SYNO.Core.Share.PermissionReport` `export_status` | `task_id` | `{finish: true, success: true, auto_remove: false}` without `data` once written (an `info` echo of the request was recorded too); otherwise `{data: {status}}` with DSM's word for the task, `{data: {status: "cancelled"}}` after `export_stop`. DSM's dialog keeps polling only at `initializing` and `scanning`; `ReportStatus` returns a `ReportState` {Done, Written, Status} | |
| `SYNO.Core.Share.PermissionReport` `export_stop` | `task_id`, `bg_taskid` | no data; also after the task finished | `task_id` a seen id (`SYNO.Core.Share.PermissionReport.task`), registered from `export`'s reply under the save folder's shared folder |

| Code | Meaning |
|---|---|
| 402 | Snapshot `list` and `get_share_conf` of a missing shared folder |
| 3304 | `export_status` once the task failed: a missing folder, or a NAS path ("volume not found") |
| 5801 | Recycle bin `start` for a missing shared folder (`errors.msg`) |

Snapshot `create` v1 `{name, snapinfo: {desc, lock}}` works directly, without `SYNO.Entry.Request`, and answers the new snapshot's name; the provider does not declare it. The report is `Synology_PermissionReport_<yyyymmdd-hhmmss>.csv` in the save folder, and DSM keeps the last save folder (`get_config`'s `last_save_path`, not called) after every export.

### NFS rules: `SYNO.Core.FileServ.NFS.SharePrivilege`

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `load` | `share_name` | `{rule: [{client, privilege, root_squash, async, insecure, crossmnt, security_flavor {sys, kerberos, kerberos_integrity, kerberos_privacy}}]}` in order | |
| `save` | `share_name`, `rule`: the whole ordered list | no data | `share_name` is a name |

| Code | Meaning |
|---|---|
| 2370 | `load` or `save` for a missing shared folder |
| 2371, 2372 | `save` on a shared folder that is a mount point, or an HFS+ mount point |
| 2331 | `save` of a Kerberos rule while DSM's NFS Kerberos key is not usable |
| 3300 | A `save` DSM will not accept |

`save` replaces the list and keeps its order; DSM takes and keeps rules whether the NFS service ([File services](#file-services-synocorefileserv-and-neighbours)) runs or not, and accepts the same client twice. The resource maps `privilege` `ro`/`rw` to `read_only`/`read_write`, `root_squash` `root`, `admin`, `guest`, `all_admin`, `all_guest` to `none`, `root_to_admin`, `root_to_guest`, `all_to_admin`, `all_to_guest`, `insecure` to `allow_nonprivileged_ports`, `crossmnt` to `cross_mount`, and the flavours to `sys`, `krb5`, `krb5i`, `krb5p`. A `client` with a space in it and an empty flavour list answer 2301; a client of 512 characters answers success and leaves the shared folder without a rule, so the resource takes at most 393 bytes, the longest DSM keeps with every option on (428 with the fewest). DSM refuses `=`, `|`, quotes and parentheses in a client (2301), turns a tab into two rules, and stores nearly anything else, netgroups and wildcards included, without checking it; the resource refuses those and a prefix length or netmask that is not one. `save` stores `client` exactly as sent: netmask form (`192.0.2.0/255.255.255.0`), upper-case IPv6 (`2001:DB8::/32`), an address with host bits (`198.51.100.5/24`), an expanded IPv6 address and mixed-case host names all read back unchanged. Create refuses a shared folder that has any rule, even the configured ones, since destroying an adopted rule set would remove rules Terraform never wrote, and saves the list; update refuses when DSM's rules differ from the prior state ("NFS rules changed after the plan"); both read back until `load` shows the list in order. Read holds state while the shared folder is missing and drops it with a warning when the folder's UUID changed. Delete saves an empty list.

### Quotas: `SYNO.Core.Quota`

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `get` | `name`, `support_share_quota` true, `subject_type` `group` for a group | `user_quota` or `group_quota`: one entry per volume `{volume, quota_status, deduped, support_share_quota, shares}`, each share `{name, description, quota}` (MB), a user's also `group_limit` and `used` | |
| `set` | `name`, `user_quota` or `group_quota`: `[{share, quota}]` | `{}` | `name` and every `[].share` are names (two descriptors, one per list) |

| Code | Meaning |
|---|---|
| 5401 | A missing user or group; a `set` naming a missing shared folder |

`set` merges: rows it does not name keep their quota, so `Set` holds `dsm.Serialize(c, "SYNO.Core.Quota/<user|group>/<name>")`, the name lower-cased, and the quota writes of one principal go one at a time. 0 is no quota. Volume entries (`{volume, quota}`, for ext4 volumes) are not built. Create refuses a non-zero quota DSM already has; delete sets 0; read leaves state at 0 or 5401, holds it while the shared folder is missing and drops it with a warning when the folder's UUID changed.

### Windows ACL: `SYNO.Core.ACL`

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `get` | `type` `all`, `file_path` (path on the volume), `include_noname_rules` | `{acl: [{owner_type, owner_name, owner_id, permission_type, permission (13 flags), inherit {child_files, child_folders, this_folder, all_descendants}, level}], acl_editable, change_permission, is_acl, is_inherited}` | |
| `set` | `file_path`, `files` (path on the volume), `dirPaths` (NAS path), `change_acl`, `rules` (explicit entries), `inherited`, `acl_recur` false | `{task_id}` (`<account>/setacl…`), also without `acl_recur`; 5-minute per-attempt timeout | `file_path`, `files`: real paths, depth 2; `dirPaths`: NAS path, depth 2 |
| `status` | `task_id` | `{finished}`; a failed task answers its code (6211 for an unknown principal); 117 once stopped | |
| `stop` | `task_id` | no data | seen id (`SYNO.Core.ACL.task`), registered from `set`'s reply |

| Code | Meaning |
|---|---|
| 403 | A NAS path, or a path in a missing shared folder |
| 3321 | More entries than DSM keeps (200) |
| 6200 | A missing path inside an existing shared folder |
| 6201, 6212 | A volume or mount point without ACL support |
| 6210 | DSM refused an entry for `administrators`; the trigger was not recorded. An entry that allows `administrators` everything is stored |
| 6211 | An entry naming a user or group DSM does not have |
| 6213, 6216 | The file system has no room for the ACL |

`Everyone` has `owner_id` 4294967295. A shared folder's root has `administrators` as its one explicit entry and `is_inherited` false; a new folder inside it has none, with the root's entry at level 1. `set` on a file with `inherit` all true (`this_folder`, `child_folders`, `child_files`, `all_descendants`) reads back unchanged; a file DSM created without a Windows ACL reads `is_acl: false`, `is_inherited: false`, with its POSIX owner, group and everyone as explicit entries. A shared folder's root is imported with `inherit_parent = false`; an entry on it that no access level expresses makes `synology_share_permissions` fail its read as custom. An entry whose principal DSM no longer knows is read like any other, and an update, which sends only the planned entries, drops it unless the configuration keeps it. The resource never adopts: create refuses a path with other explicit entries (entries that are exactly the configured ones pass, so a tainted or replaced ACL is recreated over the entries it wrote) or, while the configuration does not set `inherit_parent`, one that does not inherit; a value it sets is written; `set`s, waits for the task, then `stop`s it as DSM's dialog does (a failed task, such as one for a principal DSM does not have, is the write's error); reads back until the explicit entries (compared as a set) and inheritance show; keeps the configured order in state when DSM lists the same entries in another; refuses an update when DSM's entries differ from the prior state; forgets on destroy.

The NFS rules, quota and ACL resources find their shared folder with `share.Find` and record its UUID.

### System information: `SYNO.Core.System`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `info` | none | `model`, `firmware_ver` (`DSM 7.4.1-90080 Update 2`), `firmware_date`, `serial`, `time_zone` (`Amsterdam`), `time_zone_desc`, `up_time`, `time`, `ram_size`, the CPU, NTP and attached devices | |

`systeminfo.Read` reads the model, `firmware_ver`, the serial and the time zone, and parses `firmware_ver` as `DSM <release>-<build>[ Update <n>]` into the release, build and update numbers (0 without `Update`); a version of another form leaves them nil instead of failing the read. `Tested` compares them with `TestedVersion`, `TestedBuild` and `TestedUpdate`, which a test ties to `dsmtest.Version`. Values that change on every read, the uptime and the clock, are not read, so the data source does not change between plans. The Info Center asks with version 1 or 3; DSM 7.4.1 answers the same keys on versions 1 to 3, and the provider uses 1. It needs an administrator's session.

The `network` family sends the same method with `type` `network` (its own descriptor), which answers the host's network summary instead; `nif` carries each port's `mac` by `id`. The host name it also returns is never read.

### Network: `SYNO.Core.Network.*` (read only)

| Method | Parameters | Answer |
|---|---|---|
| `Network.Interface` `list` v1 | none | A bare array of every interface: `ifname`, `ip`, `mask`, `speed`, `status`, `type`, `use_dhcp` |
| `Network.Ethernet` `list` v2 | none | A bare array of the Ethernet ports only (no PPPoE): adds `gateway`, `dns`, `mtu`, `enable_vlan`, `vlan_id`, `ipv6` and HA fields |
| `Network.Bond` `list` v2 | none | A bare array of bonds; DSM's pages read `ifname`, `status`, `slaves` (objects with `ifname`) |
| `Network.OVS` `get` v1 | none | `{enable_ovs}` |
| `System` `info` v1 | `type` `network` | As above |

`network.Interfaces` joins the three lists by interface name; a missing or duplicated name fails the read. With Open vSwitch on, the interface list names `eth0` `ovs_eth0`, and the join also matches a name with or without the `ovs_` prefix, so `ovs_eth0` gets the Ethernet details and MAC of `eth0` (DSM's UI and SAN Manager strip the prefix the same way). VLAN id is reported only while `enable_vlan` is on. Every list is read with `dsm.DecodeArray`, so absent data is an error, not an empty list.

### Storage: `SYNO.Core.Storage.*` (read only)

| Method | Parameters | Answer |
|---|---|---|
| `Storage.Volume` `list` v1 | `offset` 0, `limit` -1, `location` `internal`, `option` `include_cold_storage` | `{volumes, total, offset}`, each with `volume_path`, `fs_type`, `volume_attribute`, `volume_quota_status`, `status`, `readonly`, `crashed`, and sizes as decimal strings (`size_total_byte`, `size_free_byte`) |
| `Storage.Pool` `list` v1 | `offset` 0, `limit` -1 | `{pools}` without a total; empty on a virtual DSM |
| `Storage.Disk` `list` v1 | `offset` 0, `limit` -1 | `{disks}` without a total; empty on a virtual DSM |

`dsm/storage` declares `Storage.Volume` `list`, checked with `dsm.DecodeList` and with a 6-minute per-attempt timeout (Storage Manager's own); the volume data sources and the plan-time checks of [Shared folder](#shared-folder-synocoreshare) both use it. `get` answers a missing volume with 117, which the client treats as transient, so the provider never calls it. Pools and disks are read with `dsm.DecodeArray` under their key; their fields are read leniently and have not been recorded, since a virtual DSM has none.

### Storage maintenance: `SYNO.Storage.CGI.Storage`, `SYNO.Storage.CGI.BtrfsDedupe`

Three settings resources: `synology_storage_scrubbing_schedule` (ID `scrubbing`), `synology_storage_space_reclamation_schedule` (ID `space-reclamation`) and `synology_storage_dedupe_schedule` (ID `dedupe`). Run windows are `map(set(number))` keyed by day name; a day without hours is left out of the map and refused in configuration.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `Storage` `load_info` | none | Storage Manager's view; the provider reads `volumes[]` and `storagePools[]`: `space_path`, `is_scheduled`, `data_scrubbing.can_do_schedule`, `vol_path`, `pool_path`; 10-minute per-attempt timeout | |
| `Storage` `get_schedule_plan` | none | `{schedule: {interval, start_time, next_start_time, schedule_enabled, run_time_option, schedule_plan, sche_pool_order, sche_is_running}}` | |
| `Storage` `set_data_scrubbing_schedule` | `schedule_spaces`: every schedulable space `{space_path, scheduled "1"/"0"}`; `sche_pool_order`: the scheduled space paths in run order, joined by spaces | no data | settings |
| `Storage` `set_schedule_plan` | `set_new_schedule`, `start_time` (epoch s), `schedule_plan`, `interval`, `scheEnabled` 0/1, `runTimeOption` | no data | settings |
| `Storage` `get_space_reclaim_schedule` | none | `{schedule_table, run_time_option, delay_end_time}` | |
| `Storage` `set_space_reclaim_schedule` | `schedule_table`, `run_time_option` | no data | settings |
| `BtrfsDedupe` `get_schedule_plan`, `set_schedule_plan` | `schedule_plan` | `{schedule_plan}` | settings (`set`) |

A schedule plan is 168 characters of `0`/`1`, index `24 * day + hour`, day 0 = Sunday (Storage Manager reads `charAt(24*getDay()+hour)`; DSM's default dedupe plan, weekends whole and weekday nights only, reads that way). Scrubbing `interval` is an enum, not months: 1 = monthly, 2 = every 3 months, 3 = every 6 months, 4 = yearly; 0 on a DSM that never had a schedule. Both scrubbing writes are sent in Storage Manager's order, spaces first, and read back together. An apply reads `load_info`, which lists the spaces DSM can scrub, once. The configured spaces are checked against it only when their order would change, and an order changed in DSM after the plan stops the apply only when it would be overwritten. Every write to `SYNO.Storage.CGI.Storage` (scrubbing and space reclamation, which live in one Storage Manager configuration) holds one in-process lock, `dsmstorage.Lock`, from the read before it to the read that confirms it. `available_spaces` lists the storage pools `load_info` offers, and the volumes only on a DSM without pools, as Storage Manager's form does. Turning the schedule off sends `set_new_schedule` false, as Storage Manager does.

### S.M.A.R.T. test tasks: `SYNO.Storage.CGI.Smart.Scheduler`

`synology_storage_smart_test_task` manages the tasks of Storage Manager > HDD/SSD > Settings > Test Scheduler through `SYNO.Storage.CGI.Smart.Scheduler` (1, JSON), as Storage Manager's own page calls it. The tasks are Task Scheduler tasks: they share its ids, and `SYNO.Core.TaskScheduler` lists them with type `custom`, so `synology_tasks` shows them. The API names its schedule keys differently from Task Scheduler's v4 (`min`, `repeat`, `week_name`), and offers less: days of the week, or a date with a repeat, and an hourly repeat. The family has its own codec for it, `SmartTestSchedule`.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `list` | none | `{items, total}`: every test task, each with `id`, `task_name`, `enabled`, `next_trigger_time` and the text DSM shows | |
| `get` | `id`; `-1` for the values of a new task | `{task: [{basic, app, schedule}]}`: `basic` with `id`, `task_name`, `owner`, `enabled` (`on` when it is); `app` with `test_type` (`smart`, or `adv` and `all` for IronWolf tests), `test_style` (`quick`, `extend`), `test_range` (`all`, or `sel` with `selected_disks`), `adv_test_range`; `schedule` with `date_type`, `week_name`, `date`, `repeat`, `hour`, `min`, `repeat_hour`, `repeat_min`, `last_work_hour` | |
| `set` | `basic` and `app`, the same object: `id` as text (`"-1"` creates), `test_type`, `task_name`, `owner`, `enabled` (`"true"`/`"false"`), `test_style`, `test_range`, `adv_test_range`; and `schedule` | No data | `task_name` in both; for a write of an existing task, `id` a seen id in both |
| `delete` | `tasks`: a list of ids | No data | `tasks[]` seen ids |

| Code | Meaning | Provider |
|---|---|---|
| 117 | `get`, `set` and `delete` of an id DSM does not have; a `set` whose name another test task has (`errors` `{reason}`). DSM did not act. It is also DSM's code for a busy system | The client treats 117 as an unknown outcome: the list decides absence, a create refuses a taken name from the list read before it, and every write is read back |

A write sends back what DSM holds and the provider does not manage (`SmartTestKept`), as Storage Manager's form does: the owner, the range of IronWolf tests, and the half of the schedule the frequency does not use. A create reads those from `get` of `-1` first; a failure of that read is a create that was never sent (`NotSentError`).

### Surveillance Station cameras: `SYNO.SurveillanceStation.Camera`

`synology_surveillancestation_camera` manages the cameras of Surveillance Station (IP Camera) through `SYNO.SurveillanceStation.Camera` (JSON), a package API that is there only while Surveillance Station is installed. The calls are those of the published Web API and of Surveillance Station's own pages, recorded on Surveillance Station 9.3.0. The provider's DSM session reaches it without a session of its own.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `List` (9) | `blIncludeDeletedCam`, `privCamType` 1, `basic` | `{cameras}`, without a total: every camera, those deleted with their recordings kept included, each with `id`, `newName`, `enabled`, `deleted`, `status` | |
| `GetInfo` (8) | `cameraIds` (ids joined by commas), `privCamType` 1, `blIncludeDeletedCam`, `basic`, `camAppInfo` | `{cameras}`, empty for an id Surveillance Station does not have; `camAppInfo` adds `detailInfo`, what the Edit dialog shows: `camName`, `camIP`, `camPort`, `camVendor`, `camModel`, `camUserName`, `connectionOverSSL`, `camChannel`, `camRtspProtocol`, `camFov`, the recording stream (`camResolution`, `camFps`, `camRecBitrateCtrl`, `camQuality` as text, `camRecCbrBitrate`), `camRecTime`, `camPreRecTime`, `camPostRecTime`, the rotation (`camIsRotByDate`, `camRotByDate`, `camIsRotBySpace`, `camRotBySpace`), `camSchedule` (seven lists of 48 numbers), the custom triggers (`custom1DetectArr`, `custom1DIDetect`, and the same for 2) and the password, masked | |
| `Save` (9), no `id` | `newName`, `ip`, `port`, `vendor`, `model`, `userName`, `password`, `connectionOverSSL`, `recordTime`, `preRecordTime`, `postRecordTime`, `enableRecordingKeepDays`, `recordingKeepDays`, `enableRecordingKeepSize`, `recordingKeepSize`, `recordSchedule`, and where the configuration names them `channel`, `rtspProtocol`, `fov` and the custom triggers | `{cameras: [the new camera]}`, with its `id`. `userName` and `password` must be there, and may be empty: without either, 401 | `newName` a prefixed name, `ip` a documentation address |
| `Save` (9), with `id` | `id` and only what changes, of the parameters above and `stream1` `{resolution, fps, bitrateCtrl, constantBitrate, quality}` | The camera | `id` a seen id; `newName` and `ip` as above when sent |
| `Enable`, `Disable` (9) | `idList` | No data | `idList` a seen id |
| `Delete` (9) | `idList`, `keepRecording`, `blIncludeDeletedCam` | No data | `idList` a seen id |

| Code | Meaning | Provider |
|---|---|---|
| 400 | `Enable`, `Disable` and `Delete` of an id Surveillance Station does not have; a `Save` with a field of view the model does not have, and a create of a model the device pack does not have when a field of view is sent with it | Reads decide absence first; the rest is reported |
| 105 | The shared code for a missing privilege. Surveillance Station answers it now and then for an account that has the privilege: to one `GetInfo`, and once to every camera and time lapse call of a fresh session while its notification and licence calls in that session worked; the cause is not known | The family reads again after 1, 2 and 3 s in the same session, the last time with 105 as a `SessionCode`, so that a refused last read is sent once more in a fresh session; then it reports the code, saying to run again |
| 403 | A create while no camera licence is free | Reported; a virtual DSM has no licence |
| 418 | `Save` of an id Surveillance Station does not have | Reads decide absence first |
| 420 | `Save` of a name another camera has, a deleted camera that kept its recordings included. Nothing is created or changed | A create and a rename refuse a taken name from the list, before sending |
| 508 | A create whose vendor or model the device pack does not have | Reported |
| 510 | `Save` with a channel the model does not have | Reported |
| 515 | `Save` with a resolution, frame rate or quality the model does not offer. Nothing of that `Save` is stored | Reported |

Surveillance Station stores a camera it cannot reach, and answers a create or a change of model only when it has tried to reach it: at once for most models, after more than half a minute for some vendors. The two `Save` descriptors therefore have a timeout of five minutes, and a create whose reply is lost is resolved by the name ([Cameras](#cameras)). `Save` with an `id` is a partial write, so the family sends only what differs from the camera it read (`CameraSpec.changes`). A change of vendor or model puts the field of view, the stream, the protocol and the custom triggers back to the new model's defaults, so it is sent alone, the camera is read again, and the rest is written against that read. A model that offers a choice of field of view (`fov`, such as `4:3` and `16:9`) offers other resolutions and frame rates in each, and a change of it puts the stream back to the defaults of the new one: it is sent alone too, after the model. `stream1` is always sent whole, with `constantBitrate` as a number: sent as text, Surveillance Station stores 0. It takes any number as `rtspProtocol`; the provider sends only the ones it has names for.

`recordSchedule` is 336 characters, one per half hour from Sunday 00:00: 0 none, 1 continuous, 2 motion detection, 3 and 4 the two custom modes, whose triggers are bit sets in two words (`custom1DetectArr`; the family's `events` table names the bits) and a mask of digital inputs (`custom1DIDetect`). The provider writes one mode for the whole week. `SYNO.SurveillanceStation.Info` `GetInfo` (8) answers `cameraNumber` and `liscenseNumber`, which the tests read to skip on a DSM without a free licence.

### Surveillance Station time lapse tasks: `SYNO.SurveillanceStation.TimeLapse`

`synology_surveillancestation_time_lapse_task` manages the tasks of Surveillance Station's Time Lapse through `SYNO.SurveillanceStation.TimeLapse` (1, JSON), as that application's own page calls it.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `ListTask` | none | `{task, total}`: every task, those deleted with their videos kept included, each with `id`, `name`, `cameraId`, `enabled`, `deleted`, `type` (1 once over a time range, 2 on a schedule), `schedule` (336 characters, `1` for a half hour the task runs in), `streamProfType`, `compressFactor`, `videoSmooth`, `trucateMinute` (as Surveillance Station spells it), `blReduceTimeFactor` with `reducedCompType`, `reducedCompressFactor` and `detectMode` (event ids joined by commas), and the rotation (`blLimitByDate`, `dayLimit`, `blLimitBySize`, `sizeLimitGB`, `blRotateFile`) | |
| `SaveTask`, no `id` | Everything the form sends: `name`, `cameraId`, `cameraName`, `type`, `enabled`, `schedule`, `recStartTime`, the settings above, `blCustomFolder`, `customFolder` | `{success}`, which names no task | `name` a prefixed name, `cameraId` a seen camera id |
| `SaveTask`, with `id` | `id` and the provider's settings, never `cameraId` or `type` | `{success}` | `id` a seen id, `name` a prefixed name |
| `DeleteTask` | `id` (text), `keepRec` (0 or 1) | No data | `id` a seen id |

| Code | Meaning | Provider |
|---|---|---|
| 105 | A create for a camera Surveillance Station does not have: its code for a missing privilege. `ListTask` answered it too, once, with the camera calls of the same session | The camera is read first; `ListTask` is read again as the camera reads are |
| 400 | `SaveTask` of an id Surveillance Station does not have | Reads decide absence first |
| 401 | `DeleteTask` of an id Surveillance Station does not have; a `SaveTask` of an existing task that names a camera | Reads decide absence first; the camera is never sent for an existing task |
| 419 | `SaveTask` of a name another task has, a deleted task that kept its videos included. Nothing is created or changed | A create and a rename refuse a taken name from the list, before sending |

A create that lacks a setting stores a zero for it, so the family sends everything Surveillance Station's form sends. A `SaveTask` that names `type`, as a create must, keeps the limit by days on whatever `blLimitByDate` it is sent: a task without that limit is created with it and written once more, without the type. With an `id`, `SaveTask` changes what it is sent and leaves the rest; the family sends all the settings it manages every time, so that none is left to what another implies. A task's camera cannot change. Deleting a camera deletes none of its tasks, so the camera sweep of the tests sweeps the tasks first. `detectMode` holds the ids of the events a task slows down for (`timeLapseEvents` names them), at the speed of the recording (`reducedCompType` 1) or at a rate of its own (0, with `reducedCompressFactor`).

### Surveillance Station notification filters: `SYNO.SurveillanceStation.Notification.Filter`

`synology_surveillancestation_notification_filters` manages Notification > Rules through `SYNO.SurveillanceStation.Notification.Filter` (1, JSON), on the shared settings engine. `Get` answers `{list}`, one entry for every event this install lists, each with `eventGroupType`, `eventType` and `filter`: a bit for each way it notifies, 1 by e-mail, 2 by SMS, 4 by a push to its mobile applications and 32 by a webhook. `Set` takes filters by event type, each type a parameter of its own (`KeyedParams`), changes those and leaves the others, and answers without data; it is a settings write. It takes any bits, and ignores a type it does not list: an install lists only the events of what it runs, so the resource refuses, before the write, an event the list does not have. The family names the event types after Surveillance Station's own page (`notificationEvents`, by type from 1). The resource holds one set of events for each way of notifying; a set is the whole of its way, and a write sends only the events whose filter changes, with the bits of the ways the configuration leaves unset as they are. The version 2 of `Get`, which adds the page's titles, is not used.

### Surveillance Station licences: `SYNO.SurveillanceStation.License`

`synology_surveillancestation_license` manages one camera licence key of Surveillance Station (Licence) through `SYNO.SurveillanceStation.License` (1, JSON), as that application's own page calls it. A test DSM may not hold a real key, since adding one binds it to that NAS, so the four methods were recorded on Surveillance Station 9.3.0 when a real key was added, deleted and added again outside the tests.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `Load` | none | `{license, license_num, key_total, key_used, key_max, ...}`: every licence, each with `id`, `key` (in clear, in capitals), `quota` (cameras it allows), `install_date` and `expired_date` (epoch seconds, 0 for none), `isExpired`, `isMigrated` and `ownerDsId`. The licences the model comes with are one entry, id 0, key `default`; without a key, `license` is sometimes left out and `license_num` counts that entry alone | |
| `VerifyKey` | `licenseList` (keys), `serverId` 0 | `{verify_key, keyInfo, blacklist}`: the cameras the keys allow (0 for a key that is not one), each key's `quota`, and the keys activated more often than Synology allows. It changes nothing, but sends the key to the activation server | a read; `AddLicense` runs the add's guard first |
| `AddKey` | `licenseList`, `serverId` 0 | the `Load` list, with `activationErrorList`, `activationInvalidList` and `activationWarningList`. The one add sent without a `VerifyKey` first was answered 105 | each key, as a seen id: never admitted |
| `DeleteKey` | `lic_list` (ids joined by commas) | the `Load` list, without `activation*` lists. A deleted licence's id is not given again | `lic_list`, a seen id: never admitted |

| Code | Meaning | Handling |
|---|---|---|
| 105 | Seen once on an `AddKey` no `VerifyKey` preceded; Surveillance Station also answers it now and then to a session it serves, so whether it needs the verification is not known | The family always verifies first, as the page does |
| 406 | A recording server Surveillance Station manages cannot be reached (from the page) | Reported |
| 440 | Synology's activation server cannot be reached (from the page) | Reported |
| 441 | The activation server refused a key, in `errors.activationInvalidList` (from the page) | Reported |
| 448 | Surveillance Station cannot verify the activation server's certificate (from the page) | Reported |

`AddKey` has Surveillance Station activate the key with Synology's activation server, which binds it to the NAS, and `DeleteKey` gives it back there. The family verifies a key first, as the page does, and does not send `AddKey` for a key the verification blacklists or gives no cameras. The page runs `TestActivation` before a delete and warns that a delete the activation server does not hear of leaves the key bound; the provider does not, and lets Surveillance Station decide. The page encrypts `licenseList`; the provider sends it as it is, which Surveillance Station takes. The answer to an add names no new id, so the family holds one lock for every licence write, refuses a key `Load` already lists, and finds the new licence by its key, compared without regard to case as the page does. The resource is bound to the licence's id, and takes an id that holds another key for a licence deleted outside Terraform. A replace gives the key back and activates it again, so `deletion_protection` covers it as well as a destroy: `ModifyPlan` refuses a destroy and a key that differs, a key that is not known until apply plans no replace while the licence is protected (the apply plans again with the key known, where the same key changes nothing and another is refused), and `Delete` refuses a protected licence before it sends anything, which stops the replace of a tainted one. A key carries nothing the acceptance tests' prefix can mark, and no licence is registered with the write guard, so the guard refuses both writes, without quoting the key; the acceptance contract only reads.

### iSCSI: `SYNO.Core.ISCSI.LUN`, `SYNO.Core.ISCSI.Target`

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `LUN` `list` | `types`: every LUN type, `additional` `is_action_locked`, `is_mapped`, `allocated_size`, `status` | `{luns}`: `uuid`, `name`, `location`, `size`, `type_str`, `status`, `description`, ... | |
| `LUN` `create` | `name`, `description`, `location`, `size` (bytes), `type` `BLUN`, `dev_attribs` (write-same, compare-and-write, extended copy and snapshots on, unmap off, as the wizard sends for a thin Btrfs LUN) | `{lun_id, uuid}` | `name` |
| `LUN` `set` | `uuid`, `description`; `new_size` only when growing | no data | `uuid`, a seen id |
| `LUN` `delete` | `uuid` `""`, `uuids`, `is_soft_feas_ignored` false | no data | each `uuids` item, a seen id |
| `Target` `list` | `additional` `mapped_lun`, `connected_sessions`, `status` | `{targets}`: `target_id`, `name`, `iqn`, `auth_type`, `user`, `mutual_user`, `mapped_luns[].lun_uuid`, `connected_sessions`, and the CHAP passwords in clear (never decoded) | |
| `Target` `create` | `name`, `iqn`, `auth_type` 0/1/2, `user`, `password`, `mutual_user`, `mutual_password` | `{target_id}` | `name` |
| `Target` `set` | `target_id` (as a string) and the fields to change; passwords only when they change | no data | `target_id`, a seen id |
| `Target` `delete` | `target_id` (string) | no data | `target_id` |
| `Target` `map_lun`, `unmap_lun` | `target_id`, `lun_uuids` | no data | `target_id`, and each `lun_uuids` item seen as a LUN |

| Code | Meaning |
|---|---|
| 18990002 | The volume has no room (SAN Manager's table) |
| 18990403 | `LUN create` with a description over 127 bytes |
| 18990502 | `LUN set` with a size DSM does not take, such as a smaller one |
| 18990531 | No such LUN: `set`, `delete`, `map_lun` and `unmap_lun` |
| 18990538 | `LUN create` with a taken name |
| 18990541, 18990542 | LUN or target limit reached (SAN Manager's table) |
| 18990701 | `Target create` DSM cannot use, such as one without an IQN |
| 18990708 | `Target create` with CHAP and no password; `set` turns CHAP on without one |
| 18990722 | No such target: `set`, `delete`, `map_lun` and `unmap_lun` |
| 18990744 | `Target create` with a taken name |
| 18990745 | `Target create` with an IQN another target has; `set` takes such an IQN, and both targets then have it |

The LUN writes carry a 5-minute per-attempt timeout. LUN create, set and delete hold the LUN API's in-process lock, and target create, set, delete, `map_lun` and `unmap_lun` the target API's, because DSM hands out LUN and target ids by itself (a new target gets the lowest free id). What DSM does with overlapping writes was never recorded. Target create keeps an IQN's case as sent (`iqn.2000-01.com.Example:...` reads back unchanged), so the provider refuses nothing for case.

### File Station: `SYNO.FileStation.*`

| Method | Parameters | Answer | Guard checks |
|---|---|---|---|
| `List.getinfo` | `path`: JSON array, `additional` `real_path`, `size`, `owner`, `time`, `perm`, `mount_point_type` | `files`: one entry per path; a missing path is an entry with `code` 408 | |
| `List.list` | `folder_path`, `offset` 0, `limit` 1 | `total`, the full count | |
| `CreateFolder.create` | `folder_path` and `name`: JSON arrays; `force_parent` | | each `folder_path` (depth 1); each `name` a leaf |
| `Upload.upload` | multipart, plain text: `path`, `create_parents`, `overwrite`, file part last; session also in the `id` cookie | `{blSkip, file, pid, progress}` | `path` (depth 1) |
| `Download.download` | `path`: JSON array, `mode` `download` | the file as an attachment | |
| `Delete.delete` | `path`: JSON array, `recursive` false | | each `path` (depth 2) |
| `Delete.start` v2 | `path`: JSON array, `recursive` true, `accurate_progress` false | `{taskid}` | each `path` (depth 2) |
| `Delete.status` v2 | `taskid` | `{finished, path, processed_num, processing_path, progress, total, has_dir, found_*}` | read |
| `MD5.start` / `status` v2 | `file_path` / `taskid` | `{taskid}` / `{finished, md5}` | read |
| `DirSize.start` / `status` v2 | `path` / `taskid` | `{taskid}` / `{finished, num_dir, num_file, total_size}` | read |
| `CheckPermission.write` v3 | `path` (folder), `filename`, `overwrite` | `{blSkip}`, or an error code; writes nothing | read |
| `Rename.rename` v2 | `path`, `name`: one-item JSON arrays | `{files: [{isdir, name, path}]}` | each `path` (depth 2); each `name` a leaf |
| `CopyMove.start` v3 | `path`: JSON array, `dest_folder_path`, `remove_src` true, `accurate_progress` false; never `overwrite` | `{taskid}` | each `path` (depth 2); `dest_folder_path` (depth 1) |
| `CopyMove.status` v3 | `taskid` | `{finished, status, progress, errors?, skipstatus, dest_folder_path, ...}` | read |
| `Sharing.list` v3 | `offset` 0, `limit` -1, no `filter_type` | `{links, offset, total}` | read |
| `Sharing.create` v3 | `path`: JSON array; `protect_type`, `protect_users`, `protect_groups`, `date_available`, `date_expired`, `expire_times`, and `password` (a `Secret`) | `{has_folder, links: [link]}` | each `path` (depth 1) |
| `Sharing.edit` v3 | `id`: JSON array; every field of `create` but `path`; `password` when sent | no data | each `id` seen (scope `SYNO.FileStation.Sharing`) |
| `Sharing.delete` v3 | `id`: JSON array | no data | each `id` seen |
| `Mount.mount_iso` v1 | `source`, `mount_point`, `auto_mount`, `user_set` true | no data | `mount_point` (depth 2); `source` (depth 2) |
| `Mount.unmount` v1 | `mount_type` `iso`, `is_mount_point` true, `mount_point` | `{UseDefPath}` | `mount_point` (depth 2) |
| `Mount.List.get` v1 | none | `{mountConfig: {enable_iso_mount, enable_remote_mount}, isoList, remoteList}`; items `{actor, auto_mount, date, mount_point, source, type}` with volume paths; `auto_mount` is `yes`, `no` or `fail` | read |

Never called: `Sharing.clear_invalid` (deletes every broken or expired link on DSM), `Mount.List.remount` (remounts every mount of a kind), `Mount.List.unmount` and `reconnect` (keyed by volume paths the guard cannot check), `Mount.mount_remote`, the tasks' `stop`, `BackgroundTask`, `CheckExist` and `VirtualFolder`. MD5, DirSize and `CheckPermission.write` change nothing and are reads to the client.

| Code | Meaning |
|---|---|
| 401 | `Upload`: DSM could not use the parameters; `Sharing.delete`: no such link (`errors` names the id; the client keeps codes only) |
| 407, 409 | Not enough privilege, from DSM's UI error table; `CheckPermission.write` reads them, and 105, as not writable. `Sharing.create` answers 407 for a path its shared folder does not have (recorded) |
| 408 | A `getinfo` entry for a missing path; `Upload` into a missing folder; a per-path code of `CreateFolder`, `Rename` and `CopyMove` for a missing path or parent; `List.list` of a missing folder; `Sharing.create` of a path under a missing shared folder (the provider checks the path first); a `DirSize` task below one |
| 411 | `CheckPermission.write` in a read-only file system, such as a mounted image (recorded) |
| 414 | `Upload` of an existing file when `overwrite` is left out; per-path code of `CreateFolder` and `Rename` for a taken name |
| 418 | `MD5.start` of a missing file |
| 421 | Per-path code of `Rename`, and of a recursive delete, on a mount point (folder busy) |
| 424 | `Mount.unmount` of a folder that is not a mount point |
| 426 | `Mount.mount_iso` of a file that is not an image |
| 441 | `Mount.mount_iso` on a folder that is not empty or is a mount point |
| 599 | A task's `status` when DSM no longer has the task: never existed, or already reported finished once |
| 900 | `Delete` refused, such as a non-recursive delete of a folder that is not empty, or of a mount point; also how the task of a recursive delete ends when an image is mounted inside the folder, after it deleted the rest |
| 1001 | `CopyMove.start` refused; per-path 1003 when the destination already has the name |
| 1002 | `CopyMove.start` into a missing folder (per-path 408) |
| 1003 | Per-path code of `CopyMove`: a taken name at `start`, a move into the folder's own subtree in the finished status |
| 1100 | `CreateFolder` failed; the per-path code says why |
| 1200 | `Rename` failed; the per-path code says why |
| 1811 | `Mount.mount_iso` or `unmount` with a missing image or mount point |

A NAS path is absolute and clean (`path.Clean` leaves it unchanged, so no trailing slash, `.`, `..` or `//`), has no backslash or NUL, and starts with its shared folder. A managed path names something inside a shared folder, never the shared folder itself; a sharing link and the path data source may name a shared folder. `Stat` reads one path with `getinfo`. `Count` reads a folder's entry count from `list`'s `total`. `Download` refuses a file over 16 MiB, and callers check that the path is a file first, because DSM downloads a folder as an archive. The provider always says whether an upload overwrites, and deletes recursively only for a folder with `force_destroy`, through `Delete.start`.

**Tasks.** MD5, DirSize, CopyMove and `Delete.start` answer a `taskid`; `WaitTask` polls `status` at 0.5, 1, 2 and 4 s, then every 5 s, until `finished`. DSM drops a task the moment `status` has reported it finished, so the next call answers 599, which `WaitTask` returns as `TaskGoneError`: a status reply that was lost leaves the outcome to a read. MD5 and DirSize are reads and start once more after a 599; a move or recursive delete is decided by reading its paths, never sent again, and never stopped. A wait that outlasts its budget is a `TaskTimeoutError`, one whose context ends a `WaitStoppedError`; DSM keeps running the task in both. A task that finishes with `errors`, `status` `FAIL`, `result` `fail` or `progress` -1 is a `TaskFailedError` (codes only). A finished CopyMove reads `status` `PROCESSING`, so success is decided by the read.

**Images.** `internal/iso` writes ISO 9660 in memory: 16 system sectors, a primary volume descriptor, a Joliet supplementary descriptor (UCS-2 level 3, `%/E`) and a terminator, then L and M path tables for each volume, the directories of each volume, and the file contents, each in sorted order. Primary names are Level 1 (8.3 upper case, unique per folder with a numeric tail); Joliet names are kept as given. Every timestamp is 2000-01-01 00:00:00 UTC, and the application identifier is fixed, so equal inputs give equal bytes; `TestBuildIsDeterministic` pins one image's MD5, so a change to the writer is a deliberate one. DSM's own ISO mount reads the Joliet names, case and spaces included (recorded).

### Container Manager: `SYNO.Docker.Project`

Container Manager is a package; on a DSM without it, the API is not advertised and every call fails closed with `UnsupportedAPIError`. A project is a Docker Compose project whose folder lies in a shared folder (`share_path`, such as `/docker/app`) and whose compose file is one DSM recognises there. Every write but `create` names the project by its id, a UUID.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `list` | none | An object keyed by project id: `id`, `name`, `share_path`, `path` (on the volume), `status`, `is_package`, `containerIds`, `created_at`, `updated_at` and the web-portal fields; no content. `updated_at` moves with `update`, `stop` and the start of every build, also one that changes nothing; reads and `start` leave it | |
| `get` | `id` | As `list`, plus `content`, read from the compose file on every call, and `containers` (docker inspect, whose `State.Running` says which run) | |
| `get_share_info` | `path`: the folder | `compose_path` (on the volume), `content`, `is_docker_compose_yml_exist`; empty for a folder without a compose file or that does not exist. `content` is the file read as UTF-8, with invalid bytes replaced by U+FFFD; CRLF line endings and a UTF-8 BOM come back byte for byte | |
| `log` | `id` | An action's output, as a string: a failed build's stays through later `start` and `stop`, and a `start` answering 2202 writes none | |
| `create` | `name`, `share_path`, `content`, `enable_service_portal` false | The project, as `get`. With an existing compose file, DSM writes the content it is sent to the file, so sending `get_share_info`'s reading back rewrites a file that is not UTF-8 (a Latin-1 one) | `name`; `share_path`, depth 2 |
| `update` | `id`, `content` | The project | `id`, a seen id |
| `build`, `start`, `stop` | `id` | `{log}`: compose's output, ending in `Exit Code: N` | `id` |
| `delete` | `id` | No data | `id` |

| Code | Meaning |
|---|---|
| 1202 | `log` of a project DSM has run no action on; `get_share_info` in a shared folder that does not exist |
| 2100 | `create` in a folder that does not exist |
| 2101 | Any write while DSM builds the project, `delete`, `stop` and `update` included; DSM did not act |
| 2102 | `create` of a name another project has |
| 2103 | `create` in a folder another project uses |
| 2104 | No such project: `get`, `log` and the writes |
| 2105 | `get` of a project whose compose file is gone; `list` still shows the project |
| 2200 | `update` DSM could not write, such as for a project whose compose file is gone |
| 2201 | The build failed; `log` holds compose's output |
| 2202 | `start` of a project without containers; `log` stays as it was |
| 2206 | `create` of a name compose does not accept, such as one with capital letters |

`build`, `start`, `stop` and `delete` answer only when Docker is done, so their descriptors carry a per-attempt `Timeout` (60 min for a build, 15 min for the others); the resource's own timeouts bound them too. The family registers every project it reads with the write guard (`SeeID`). `list` and `get` record their keyed objects as `*` (`KeyedShapes`). The `*_stream` variants of the actions answer plain text and are not used.

### Container Manager: networks, containers, registries and images

`SYNO.Docker.Network`, `SYNO.Docker.Container`, `SYNO.Docker.Registry` and `SYNO.Docker.Image` are `entry.cgi`, version 1, request format JSON (Registry also advertises v2, whose `get` answers 103). They exist only while Container Manager is installed. `internal/dsm/container` declares them next to `SYNO.Docker.Project`, together with `SYNO.Entry.Request.Polling` `list` (`entry.cgi`, version 1, JSON), DSM's list of background tasks, which an image pull reads. The methods not listed below (Network `update_bip`, Registry `using`, `search`, `tags` and Docker Hub mirrors, Image `prune`, `upgrade_*`, `export`, `import`, Container `create`, `set`, `delete`, `SYNO.Docker.Migrate`) are not declared, so the client cannot send them: they restart Docker, change every pull, or are out of scope.

| API, method | Parameters | Answer | Guard |
|---|---|---|---|
| Network `list` | none | `{network: [{id, name, driver, subnet, iprange, gateway, enable_ipv6, containers: [name]}]}`, no total; `ipv6_subnet`, `ipv6_iprange`, `ipv6_gateway` only on a network with IPv6; compose-made networks too; `none` is not listed | |
| Network `create` | `name`, `enable_ipv6`, `disable_masquerade` false; `subnet`, `iprange`, `gateway` together; the IPv6 trio with IPv6 | No data | `name`; `subnet` and `gateway` required, and every address, in a documentation range (so tests never let Docker pick a subnet) |
| Network `set` | `networkName`, `containers`: the complete member list | `{add_failed, add_succeed, remove_failed, remove_succeed}`; failures are `{container, statusCode, errMsg}` | `networkName`; every container name, optional (an empty list detaches all) |
| Network `remove` | `networks`: `[{name}]` (the name alone is enough) | Success with `{failed: [{network, statusCode, errMsg}]}`; Docker's 404 for a missing network, a refusal for one with containers | `networks[].name` |
| Container `list` | `limit` -1, `offset` 0, `type` `"all"` | `{containers, total, limit, offset}`; each with `id`, `name`, `image`, `ImageID`, `State` (Docker's, `Running`, `StartedAt`, `Status`), `Labels` (compose's project label), `NetworkSettings.Networks`, `is_package`, `status` | |
| Container `start`, `stop`, `restart` | `name` | `{cpu, memory, memoryPercent, name}` (`start` adds `start_dependent_container`) | `name` |
| Container `signal` | `name`, `signal` 9 | `{}` | `name` |
| Registry `get` | `limit` -1, `offset` 0 | `{registries, total, offset, using}`; each `{name, url, enable_trust_SSC, syno}`, `username` on entries other than Docker Hub, mirror keys on Docker Hub and on entries `set` wrote | |
| Registry `create` | `name`, `url`, `username`, `password`, `enable_trust_SSC`, `enable_registry_mirror` false, `mirror_urls` [] | No data; DSM does not contact the registry | `name` |
| Registry `set` | as `create`, plus `oldname` (= `name`), `handle_mirror` false; `password` `""` keeps the stored one | No data | `name`, `oldname` |
| Registry `delete` | `name` | No data; success also for a name DSM does not have | `name` |
| Image `list` | `limit` -1, `offset` 0, `show_dsm` false | `{images: [{id, repository, tags, size, created, digest, remote_digest, ...}], total}` | |
| Image `get` | `identity`: an id or `repository:tag` | `{id, digest (sha256:…), size, env, cmd, ...}` | |
| Image `pull_start` | `repository`, `tag`, `registry` `""`, `username` `""`, `password` `""` | `{task_id}`: `@administrators/SYNO_DOCKER_IMAGE_PULL<hex>` | `repository`, allow-listed (`image`) |
| Image `pull_status` | `task_id` | `{finished: false, downloaded, description, repository (docker.io/…), tag}`, with `current` and `total` while layers download; `finished: true` once | read (changes nothing) |
| `SYNO.Entry.Request.Polling` `list` | `task_id_prefix` `SYNO_DOCKER_IMAGE_PULL`, `extra_group_tasks` `["admin"]` | `{admin: [task ids]}`: a pull task under its `pull_start` id from `pull_start` until someone reads the status reporting its end (`finished: true`, or 1202 for a failed pull); a task whose end nobody read stays listed. `{admin: null}` without any task | read |
| Image `delete` | `images`: `[{repository, tags: [tag]}]` | `{}` | `images[].repository`, allow-listed |

| Code | Meaning |
|---|---|
| 117 | Container `start`, `stop`, `restart` of a name no container has; `pull_status` of a task DSM forgot (after anyone read the reply that reported it finished, or 1202). The client treats 117 as busy (an unknown outcome for a write), so the provider decides from `list`, and for a pull from the pull-task list |
| 1004 | Image `delete` Docker refused: the image is in use, or the tag does not exist (the UI's 1400 and 1401 were never seen) |
| 1051 | Registry `create` of a name another entry has (also DSM's code for other registry-manager refusals) |
| 1202 | Image `get` of an image DSM does not have; the first `pull_status` after a pull failed |
| 1800 | Network `create` of a name another network has |
| 1802 | Network `create` Docker refused |
| 1801 | Network `set` that could not connect or disconnect every container; `error.errors` lists them |
| 1809 | Network `create` whose subnet overlaps another network's, an identical one included |

The container writes carry a 5-minute per-attempt timeout. Names are case-sensitive everywhere (`tfacc-x` and `tfacc-X` are two registry entries). Network `list`, which has no total, is read with `dsm.DecodeArray` on the `network` key, which must be present. `Container.list` records `Labels` and `NetworkSettings.Networks` as `*` (`KeyedShapes`). After a `set` that could not connect or disconnect every container, the resource names the containers that differ from the read-back. A network Docker did not remove is a `container.RemoveError`, which names only the network and an HTTP status. Registry writes hold one in-process lock (`SYNO.Docker.Registry`) from the read before them to the read-back.

### Task Scheduler: `SYNO.Core.TaskScheduler`, `SYNO.Core.EventScheduler`

Task Scheduler has two APIs: `SYNO.Core.TaskScheduler` (1-4, JSON) for scheduled tasks, keyed by a numeric id, and `SYNO.Core.EventScheduler` (1, JSON) for tasks triggered by boot or shutdown (events `bootup` and `shutdown`), keyed by name. Each has a `.Root` twin that takes `create` and `set` only (other methods answer 103), for tasks owned by root, and needs a password confirmation in the same session: the write carries `client.ConfirmPassword`'s token as `SynoConfirmPWToken` ([Password confirmation](#password-confirmation)). The family (`internal/dsm/task`) wraps a failed confirmation as a `NotSentError` holding a `task.ConfirmError`, so a refused or lost confirmation is a refusal of the write, never an unknown outcome.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| TaskScheduler `list` v3 | `offset`, `limit` (-1 for all), `sort_by`, `sort_direction` | `{tasks, total}`: every task of every kind, triggered ones too (type `event_script`, ids from 1000 renumbered on every list) | |
| TaskScheduler `get` v4 | `id`, optional `real_owner` (echoed, otherwise ignored) | The task: `name`, `owner`, `enable`, `type`, `schedule` (with `version` 4), `extra` (`script`, `notify_*`) | |
| TaskScheduler `get_history_status_list` v1 | `id` | Runs, newest first: `timestamp` (a string), `start_time`, `stop_time`, `exit_type`, `exit_code`; `[]` for a missing id | |
| TaskScheduler `create` v4, `.Root` `create` v4 | `name`, `owner`, `real_owner` (the signed-in account), `enable`, `type` `script`, `schedule`, `extra` | `{id}` | `name` |
| TaskScheduler `set` v4, `.Root` `set` v4 | as `create` with `id`, without `type`; `real_owner` the list's, or left out | `{id}` | `name`; `id` a seen id |
| TaskScheduler `delete` v2, `run` v2 | `tasks`: `[{id, real_owner}]`, `real_owner` optional | No data | `tasks[].id` seen ids |
| EventScheduler `list` v1 | none | Bare array of whole tasks, script (`operation`) included; `owner` is `{"<uid>": "<name>"}` (recorded with `KeyedShapes`) | |
| EventScheduler `result_list` v1 | `task_name` | Runs, oldest first: `result_id`, `start_time`, `stop_time`, `exit_info {exit_type, exit_code}`, `trigger_event`; no data before the first run or for a missing name | |
| EventScheduler `create`/`set` v1, `.Root` `create`/`set` v1 | `task_name`, `owner`, `event`, `depend_on_task` (`"[a][b]"`), `enable`, `notify_enable`, `notify_mail`, `notify_if_error`, `operation_type` `script`, `operation` | No data | `task_name` |
| EventScheduler `delete` v1, `run` v1 | `task_name` | No data | `task_name` |

| Code | API | Meaning | Provider |
|---|---|---|---|
| 4800 | TaskScheduler | Missing parameters; a plain write of a root-owned task (`errors` "Root need run on SYNO.Core.TaskScheduler.Root."); an owner that is no local user (`errors` "Invalid owner [<name>]") | Refusal |
| 4801 | TaskScheduler `get`, `set` | No such id | Absence is decided from the list only |
| 4802 | TaskScheduler `delete` | No such id (`errors` `{msg}`) | `AlreadyDone` for a delete |
| 4803 | TaskScheduler `run` | No such id, or a `real_owner` other than the list's | Refusal |
| 4804 | TaskScheduler `create`, `set` | DSM could not save the task (DSM's UI table; not seen live) | Refusal |
| 152 | Both `.Root` APIs | No confirmation token, or one DSM did not issue | Refusal |
| 117 | EventScheduler `create`, `set` | A taken name (`errors` "DUPLICATE_PRIMARY_KEY"); a plain write of a root-owned task | The client treats 117 as busy and an unknown outcome: a create whose answer was 117 is read once and saved, tainted, only when DSM holds exactly what was sent |

The triggered-task resource looks its owner up with `SYNO.Core.User` `list` ([User](#user-synocoreuser)), since EventScheduler stores any uid and name it is sent. Task writes through `.Root` hold `dsm.Serialize(c, "password-confirmation")` from the confirmation to the end of the write, so a parallel write's confirmation never comes in between.

### Package Center: `SYNO.Core.Package*`

Every API is `entry.cgi` with request format JSON. A package is named by its id in Package Center (`PDFViewer`), which is Synology's and cannot carry the write prefix, so package writes are guarded by the allow-list class `package` (`SYNOLOGY_ACC_WRITE_ALLOW=package=PDFViewer`). The family package is `pkgcenter`, because `package` is a Go keyword.

| API, method, version | Parameters | Answer | Guard |
|---|---|---|---|
| `SYNO.Core.Package` `list` v2 | `additional`: `status`, `startable`, `install_type`, `installed_info`, `ctl_uninstall`, `is_uninstall_pages`, `beta`, `autoupdate`, `dsm_apps` | `{packages: [{id, name, version, timestamp, additional: {...}}], total}`; `dependent_packages` is keyed by package id (`KeyedShapes`) | |
| `SYNO.Core.Package` `get_queue` v1 | `operations`: `[{pkg, version, beta, operation: start, stop or uninstall}]` | `{steps: [{pkg, operation, beta, version}]}`; more than one step means other packages are touched | |
| `SYNO.Core.Package` `feasibility_check` v1 | `type`: `install_check`, `start_check`, `stop_check` or `uninstall_check`; `packages`: ids | Success without data, or 4556 | `packages[]`, allow-listed (treated as a write: never seen to be harmless, so never re-sent) |
| `SYNO.Core.Package.Server` `list` v2 | `blforcereload`, `blloadothers`: false | `{packages, beta_packages, categories, banners}`; a package's `deppkgs`, `conflictpkgs`, `breakpkgs`, `replacepkgs`, `replaceforcepkgs` are keyed by package id; `qinst` absent means quick install | |
| `SYNO.Core.Package.Installation` `get_queue` v1 | `pkgs`: `[{pkg, operation: install, version, beta}]` | `{queue: [{pkg, beta, volume}], non_exist_pkgs, conflicted_pkgs ("a::b"), broken_pkgs, paused_pkgs, cause_pausing_pkgs, replaced_pkgs}`; dependencies first | |
| `SYNO.Core.Package.Installation` `check` v2 | `id`, `ver`, `size`, `blupgrade`, `install_type`, `install_on_cold_storage`, `blCheckDep`, and the catalogue's `deppkgs`, `depsers`, `conflictpkgs`, `breakpkgs`, `replacepkgs` | `{is_occupied, volume_count, volume_list: [{mount_point, ...}]}` | |
| `SYNO.Core.Package.Installation` `install` v1 | `name`, `blqinst` true, `volume_path`, `is_syno` and `beta` as the catalogue entry has them, `installrunpackage` | `{taskid, progress}`; a negative `progress` with `code` is a refusal inside a success reply (`pkgcenter.InstallError`) | `name`, allow-listed |
| `SYNO.Core.Package.Installation` `status` v1 | `task_id` | `{finished, success, error: {code}, progress, installing, stage, status, ...}`; an unknown task answers `{finished: true}` alone | |
| `SYNO.Core.Package.Control` `start` v1, `stop` v1 | `id`; `dsm_apps` (a list, the listed string split on spaces) for `start` | `{message, worker_message}` once done | `id`, allow-listed |
| `SYNO.Core.Package.Uninstallation` `uninstall` v1 | `id`, `dsm_apps` as listed | `{message, worker_message}` once done | `id`, allow-listed |
| `SYNO.Core.Package.Eula` `check` v1 | `package` | `{has_eula}`, plus `content` and `content_hash` when it has one (v2 answers 103) | |
| `SYNO.Core.Package.Setting` `get` v1 | `option`: `""` | `{enable_dsm, enable_email, enable_autoupdate, autoupdateall, autoupdateimportant, update_channel (bool), mailset, show_disable_autoupdate, trust_level, volume_count, volume_list, volume_status}` | |
| `SYNO.Core.Package.Setting` `set` v1 | `enable_dsm`; `enable_autoupdate`, `autoupdateall` and `autoupdateimportant`, always together | `{enable_dsm, enable_email, update_channel: "stable"}` | settings |

| Code | Meaning |
|---|---|
| 4501 | System error; seen on `Setting.Volume` `get` while no default volume is set |
| 4502 | No volume ready for packages; also every attempt to set a default volume on the test DSM |
| 4507 | The operation timed out |
| 4530 | Package Center is busy with another operation |
| 4544 | The package is already installed |
| 4545 | `get` of a package that is not installed; an uninstall of one succeeds instead |
| 4552 | Other packages depend on this one |
| 4556 | `feasibility_check` refused (hard) or wants confirmation (soft) |
| 4560 | Uninstall failed |
| 4580, 4581, 4584 | Start failed, stop failed, dependencies not running |

Only 4501, 4502, 4545 and 4556 were seen from DSM; the meanings of the others are Package Center's UI texts.

The descriptors carry per-attempt `Timeout`s: 10 minutes for `install`; 15 for `start`, `stop` and `uninstall`, or what the operation's `timeouts` have left when that is longer; 5 for both `get_queue`s and `Setting` `set`. The family registers nothing with `SeeID`: package ids are allow-listed, not prefixed names.

### Certificates: `SYNO.Core.Certificate`, `.CRT`, `.Service`

A certificate is named by DSM's id, six characters. `CRT.list` is also the binding table: every service is listed under exactly one certificate. `MakeDefault` sends `CRT.set` with the listed description and `as_default: true`, which makes the certificate the default and moves no service; every other write sends `as_default` only to keep the default certificate the default, when it imports into it or renames it. The family refuses in `SetService` a service DSM marks `user_setable: false`, and declares no `SYNO.Core.Certificate` `reset` or `export`. Binding `system/default` (DSM's own web service) and importing into the certificate that serves it are allowed: they change the certificate DSM serves on the provider's own HTTPS port, so the consumer's TLS settings (`tls_spki_sha256`, `ca_file`) must accept the new one.

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `CRT.list` | none | `{certificates: [{id, desc, is_default, is_broken, renewable, user_deletable, key_types, signature_algorithm, valid_from, valid_till ("Dec  5 15:18:48 2026 GMT"), subject {common_name, sub_alt_name, ...}, issuer {...}, services: [{subscriber, service, display_name, isPkg, owner, multiple_cert?, user_setable?}]}]}`; no total | |
| `Certificate.import` | multipart: text `id` ("" for a new certificate, an id to replace that certificate's material in place), `desc`, then file parts `key`, `cert`, `inter_cert` (optional); the session must also travel in the `id` cookie (`SessionCookie`), or DSM answers 119 | `{id}` for a new certificate; `{id, restart_httpd}` for a replace | `desc` a name; `id` a seen id, optional |
| `CRT.set` | `id`, `desc`, `as_default` | No data | `id` seen; `desc` a name |
| `CRT.delete` | `ids` | `{restart_httpd}` | every id seen |
| `Certificate.Service.set` | `settings: [{service: the service object exactly as listed, old_id, id}]` | `{restart_httpd}` | every `settings[].service.service` seen in scope `SYNO.Core.Certificate.Service`, which `CRT.list` registers under the service's display name: a reverse proxy rule's service is its UUID shown as its source host, so only `tfacc-` rules pass |

| Code | Meaning |
|---|---|
| 5510 | Not a PEM certificate |
| 5511 | Not a PEM private key |
| 5512 | Bad intermediate certificate |
| 5513 | Unknown cipher |
| 5514 | The key does not match the certificate (verified) |
| 5515 | Untrusted issuer |
| 5516 | Not UTF-8 |
| 5517 | The chain does not verify |
| 5518 | DSA keys are not supported |
| 5534 | Insecure certificate (1024-bit key or less) |

The write methods carry a 3-minute per-attempt `Timeout`. Whenever a write's reply says `restart_httpd: true`, the resources wait 30 seconds (`restartGrace`), as DSM's own certificate pages do, because the restart starts after the reply and a read right away may still reach the server that is about to stop; then they read `CRT.list` until it answers (`kit.Converge`, transient errors retried, within 2 minutes), and only then read the change back, with a 2-minute budget. The wait follows every such write: an import, a rename, a delete and a service move. A write whose reply was lost is read back without it. A fixed read-back budget (`provider.WithReadBackBudget`, which the offline tests set to 1 s) replaces the 30 seconds as well as the budgets. DSM never answers `restart_httpd: true` to the writes the acceptance tests make: none touches a certificate DSM serves, and the write guard admits `Service.set` only for services with a prefixed display name. A run without the guard checked it on a test DSM on 2026-12-25. Binding `system/default`, importing into the certificate serving it and the destroy that moved it back each took the 30-second wait, with `tls_spki_sha256` naming the old and the new key; a rename of that certificate restarted nothing. The certificate creates of one provider process run one at a time, from the list before the import to its outcome, because a lost create is found as the only new id that shows its description and certificate; updates are not held up by them. `CRT.set` is sent with `id` and `desc`, plus `as_default: true` for the default certificate, as DSM's editor sends with every rename; an import into the default certificate sends it too. On the same run, with a `tfacc-` certificate made the default outside the provider, an import and a rename each kept it the default. So did a rename sent without `as_default`, and making a certificate the default moved no service.

### Login portal: `SYNO.Core.AppPortal*`

| Method | Parameters | Answer | Guard |
|---|---|---|---|
| `ReverseProxy.list` | none | `{entries: [{UUID, description, frontend {fqdn, port, protocol, acl, https {hsts}}, backend {fqdn, port, protocol}, customize_headers [{name, value}], proxy_connect_timeout, proxy_read_timeout, proxy_send_timeout, proxy_http_version, proxy_intercept_errors}]}`; no total | |
| `ReverseProxy.create` | `entry`, without `UUID` | No data: the rule is found again by its source, which DSM keeps unique | `entry.description` a name; `entry.frontend.fqdn` a name when set |
| `ReverseProxy.update` | `entry` as listed, with the edits | No data | `entry.UUID` seen; `entry.description` a name; `entry.frontend.fqdn` a name when set |
| `ReverseProxy.delete` | `uuids` | No data; success for an unknown UUID | every UUID seen |
| `AccessControl.list` | none | `{entries: [{UUID, name, rules [{address ("" for every address), access}]}]}` | |
| `AccessControl.create` / `update` | `entry {name, rules}`, `UUID` on update | No data | `entry.name` a name; `entry.UUID` seen on update; every `entry.rules[].address` a documentation address or "" |
| `AccessControl.delete` | `uuids` | No data; success for an unknown UUID and for a profile rules still use | every UUID seen |
| `AppPortal.list` v2, `get` v2 | `additional: ["default_setting"]`; `id` for `get` | `{portal: [{id, display_name, enable_redirect, additional {default_setting {alias, fqdn, hsts, http_port, https_port}}}]}`; once an alias is set, `get` also has `alias`, `acl`, `fqdn`, `hsts` | |
| `AppPortal.set` v2 | the whole object `get` answered, `acl` and `fqdn` null by default, `alias` null to clear | No data | settings; `alias` a name when set |
| `AppPortal.Config.get` / `set` | `show_titlebar` | `{show_titlebar}` | settings |

| Code | Meaning |
|---|---|
| 403 | Every `AccessControl` refusal: a taken name, an address that is not an IP address or CIDR prefix, an update of an unknown UUID |
| 4103, 4105, 4106, 4107 | `AppPortal.set`: alias, HTTP port, HTTPS port, domain |
| 4154 | Another rule has this source host and port (case-sensitive), on create and update |
| 4152 | A source host of `"*"` or `""` (a source for every host is `null`), or with an underscore |
| 4155 | Another service uses the source port, also a second every-host rule on one port |
| 4156 | Invalid destination host |
| 4160 | `ReverseProxy.update` of an unknown UUID |
| 4164 | Invalid header name; `errors.index` names the header |
| 4165 | Invalid header value |
| 4166 | Two headers of one name, compared without case; `errors.index` names both |
| 4168, 4169, 4170 | Connect, read, send timeout outside 1-86400 |

A source for every host is `frontend.fqdn: null` and reads back null; DSM took a named rule on the port of an every-host rule in two runs and refused it with 4155 in a third. The write guard lets no test write a rule for every host.

Rule and profile writes are serialised per client (`dsm.Serialize`), a rule's create from its source check to its read-back. DSM serves its Web API and its desktop at `/webapi` and `/webman`, and an application at `/<alias>`; an alias is sent as configured.

### DSM web service: `SYNO.Core.Web.DSM`, `.External`

`SYNO.Core.Web.DSM` `get` v2 is read only: `http_port`, `https_port`, `fqdn`. The `webdsm` family declares it. `External.get` answers `{hostname}`, plus `http_port` and `https_port` only when set; `External.set` takes all three, null ports clearing them (verified), and restarts nothing. Guard: settings, `hostname` a name when not empty.

### DDNS reads: `SYNO.Core.DDNS.ExtIP`, `.Ethernet`

`ExtIP.list` (v2, else v1) answers a bare array `[{type ("WAN" or "ha<n>"), ip, ipv6}]`, asking a Synology service on the Internet; no external IPv6 reads `0:0:0:0:0:0:0:0`, which the provider shows as null. `Ethernet.list` v1 answers `[{ifname, ip, ipv6: [...]}]`. `DDNS.Synology` `get_myds_account` (the Synology account e-mail) is personal data and not called.

### File services: `SYNO.Core.FileServ.*` and neighbours

Every API is `entry.cgi`, JSON request format. Each setting group is one flat object read with `get` and written with `set`, which takes any subset of its keys and keeps the others, except for the keys each must carry (below). `internal/dsm/fileservice` declares each group as `Group{Get, Set, Fixed}` and reads it as a `dsm.Object`; the service package maps keys to attributes with one table per resource (`spec`), and one settings implementation serves every settings resource of the family.

| Resource | API, version | Keys every set must carry | Read-back |
|---|---|---|---|
| `synology_fileservice_smb` | `SYNO.Core.FileServ.SMB` v3 | `enable_samba` (else 2001) | 90 s |
| `synology_fileservice_smb_dfs_links` | `SYNO.Core.FileServ.SMB.MSDFS` v1: `get` answers `{max_rules, rules}`, `set {rules}` (whole list) | none | 60 s |
| `synology_fileservice_nfs` | `SYNO.Core.FileServ.NFS` v3 | `enable_nfs` (else 2301) | 90 s |
| `synology_fileservice_nfs_advanced` | `SYNO.Core.FileServ.NFS.AdvancedSetting` v1 | the whole dialog, `custom_port_enable` as a boolean (else 2301); the provider sends all seven keys | 60 s |
| `synology_fileservice_afp` | `SYNO.Core.FileServ.AFP` v1 (as DSM's UI) | `enable_afp` (else 2101) | 90 s |
| `synology_fileservice_ftp` | `SYNO.Core.FileServ.FTP` v3 | `enable_ftp` and `enable_ftps` (else 1901) | 90 s |
| `synology_fileservice_sftp` | `SYNO.Core.FileServ.FTP.SFTP` v1 | `enable` (else 1901) | 60 s |
| `synology_fileservice_rsync` | `SYNO.Backup.Service.NetworkBackup` v1 | `enable` (a set without it turns rsync off); the provider also sends `enable_rsync_account` | 60 s |
| `synology_fileservice_ws_discovery` | `SYNO.Core.FileServ.ServiceDiscovery.WSTransfer` v1 | none | 60 s |
| `synology_fileservice_transfer_log` | `SYNO.Core.SyslogClient.FileTransfer` v1 `get`/`set`, and `get_level`/`set_level` with `protocol: "cifs"` | `set_level`: all seven levels (DSM keeps exactly the levels it is sent) | 60 s |
| `synology_fileservice_time_machine` | `SYNO.Core.FileServ.ServiceDiscovery` v1 | none | 60 s |
| `synology_fileservice_ftp_security` | `SYNO.Core.FileServ.FTP.Security` v1, and `list_ftp_share`, which answers `{share: [names]}` | none | 60 s |
| `synology_fileservice_ftp_chroot_rules` | `SYNO.Core.FileServ.FTP.ChrootUser` v2: `load` answers `{rules: [{type, name, path, path_exist}], total}`, `save {rules}` (whole list) | n/a | 60 s |
| `synology_fileservice_tftp` | `SYNO.Core.TFTP` v1 | none | 60 s |
| `synology_fileservice_reflink_copy` | `SYNO.Core.FileServ.ReflinkCopy` v1 | none | 60 s |

The provider sends the configured keys whose value differs, plus the keys the group must carry, with DSM's current value read under the group's lock; every SFTP `set` carries DSM's current `portnum`, as DSM's own page sends it, so a write never moves the listener (`set` with `enable` and the current `portnum` is accepted and changes nothing). Turning SMB3 directory leasing on also sends the leasing scope, the configured one or, while `smb3_directory_leasing_scope` is unset, DSM's current one (DSM otherwise resets it to `all`). The keys a group must carry are its `Required` list, which `dsmfileservice.Write` adds. The NFS `statd_port` and `nlm_port` take 0 while the custom ports are off. Cross-field rules (the FTP passive range, the NFS custom ports, the SMB pairs) wait for values known only at apply. Rsync account writes hold one in-process lock from their first read to their read-back. The two NFS resources share one lock: both restart DSM's NFS service. NFS advanced writes do not need NFS's `enable_nfs`, which DSM's own page adds. The NFS rules of each shared folder are a separate API ([NFS rules](#nfs-rules-synocorefileservnfsshareprivilege)).

Rsync accounts (`SYNO.Core.FileServ.Rsync.Account` v1): `list` answers `{account_list: [{name, description}]}` without a total; `create` and `set` take `{name, password}`, the password in plain text (DSM's page encrypts it in the browser; the API takes it as it is); `delete` takes `{name_list}`; there is no `get` (103). Guard: `name` and `name_list[]` are names.

| Code | Meaning |
|---|---|
| 1901 | FTP or SFTP `set` without the service's enable flags; FTP `set` with an empty `ext_ip` |
| 1902 | FTP `set` with an idle timeout outside 1-7200 |
| 1903, 1904, 1951 | FTP port, passive range, SFTP port invalid or in use (DSM's UI; not exercised) |
| 1905 | FTP security: `anonymous_chroot_share` is not one `list_ftp_share` offers |
| 2001 | SMB `set` without `enable_samba`, with a workgroup DSM does not take (empty, over 15 characters, a leading space, or a symbol such as `*`), or with a `wins` that is no IP address |
| 2002 | SMB `set` with `smb_min_protocol` and no `smb_max_protocol`; a DFS link name DSM does not take |
| 2101 | AFP `set` without `enable_afp` |
| 2301 | NFS `set` without `enable_nfs`; NFS advanced `set` without the whole dialog, or with `custom_port_enable` as a number |
| 5001 | Transfer-log `get_level`/`set_level` for a protocol other than `cifs` |
| 6006 | TFTP `set` turning TFTP on while it has no root folder. DSM stores the flag all the same, and then answers 6006 to every other TFTP `set` until TFTP is turned off |
| 6012 | TFTP `set` with a client range that is not IPv4 addresses |
| 6013 | TFTP `set` with an empty `root_path`, one with a leading slash, or a folder that does not exist |
| 6705 | Rsync account `create`, `set` or `delete` for a name that is no DSM user or has no account |
| 6706 | Rsync account `create` for a user who has one |

Write guard: every setting `set` is `Settings: true`, with optional checks: Time Machine `time_machine_shares[]` and FTP security `anonymous_chroot_share` (names), chroot `rules[].name` (a name) and `rules[].path` (a NAS path), DFS `rules[].link_to` (a NAS path) and `rules[].link_name` (a leaf), TFTP `root_path` (a name: the value starts with the shared folder's name, without a slash).

### Security: `SYNO.Core.Security.*`, `SYNO.Core.SmartBlock`, `SYNO.Core.Service*`, Security Advisor, SNMP and Terminal

Three family packages: `security` (firewall reads, lookups, Auto Block, Account Protection, DoS, Security Advisor), `snmp` and `terminal`. Every settings `set` is `Settings: true`.

| API | Versions | Methods | Guard |
|---|---|---|---|
| `SYNO.Core.Security.Firewall`, `.Firewall.Conf` | 1 | `get` | |
| `SYNO.Core.Security.Firewall.Profile` | 1 | `list` (`{profile_names}`), `get {name}` (`{name, <adapter>: {policy, rules}}`; 117 for an unknown name) | |
| `SYNO.Core.Security.Firewall.Adapter` | 1 | `list` (`{adapter_names}`) | |
| `SYNO.Core.Security.Firewall.Geoip` | 1 | `list` (`{countries: [{country_code}]}`) | |
| `SYNO.Core.Service` | 3 | `get {additional: ["active_status"]}` | |
| `SYNO.Core.Service.PortInfo` | 1 | `load` | |
| `SYNO.Core.Security.AutoBlock` | 1 | `get`, `set {enable, attempts, within_mins, enable_expire, expire_day?}` (5100 for a set of `attempts` alone) | settings |
| `SYNO.Core.Security.AutoBlock.Rules` | 1 | `list {type, offset, limit}` (`{ip_info, offset, total}`), `get {ip}` (`{type: allow\|deny\|NA, record_date, expire_date}`), `create {type, ip: [...], block_days, overwrite: false}`, `delete {type, ip: [...]}` (5106 for an address the list does not hold) | `ip`, `[]`: documentation addresses |
| `SYNO.Core.SmartBlock` | 1 | `get`, `set` (keys left out are kept) | settings |
| `SYNO.Core.Security.DoS` | 2 | `get {configs: [{adapter}]}` (a bare array), `set {configs: [{adapter, dos_protect_enable}]}`; 114 for an adapter that is not an interface DSM has | settings |
| `SYNO.Core.SecurityScan.Conf` | 1 | `get`, `set {Input: {enableSchedule, weekday, hour, minute, scheduleTaskId}}` (`argGroup` too in the tests' restore only) | settings |
| `SYNO.SecurityAdvisor.Conf` | 1 | `get`, `set {group?, location?, enable_daily_report?, enable_monthly_report?}` | settings; `location` an optional NAS path |
| `SYNO.SecurityAdvisor.Conf.Checklist` | 1 | `list {group}` (114 without it; a group that is no baseline is answered too) | |
| `SYNO.SecurityAdvisor.Conf.Checklist.Alert` | 1 | `set {analyzer, label, config}` | settings |
| `SYNO.Core.SNMP` | 1 | `get`, `set` (needs `enable_snmp`; 2202 for switches that do not go together, 2201 for a write too soon after another) | settings |
| `SYNO.Core.Terminal` | 3 | `get` (with the algorithm lists), `set` (keys left out are kept; `ssh_port` is kept only from a set that leaves SSH on, and otherwise acknowledged and ignored; 2403 for an `ssh_port` another service uses; 5-minute per-attempt timeout) | settings |

`synology_security_dos_protection` finds the eligible adapters by asking DoS `get` for each name of `Firewall.Adapter list` on its own, which also gives each one's value, and its `set` carries every eligible adapter, as the Control Panel does. Auto Block's `set` always carries `enable`, `attempts`, `within_mins` and `enable_expire`, and `expire_day` when `enable_expire` is true. SNMP `get` answers the v1/v2c community (`rocommunity`) in clear text: the family keeps only whether one is set. The firewall is only read.

Auto Block lists are read page by page (500 entries); a list whose pages do not add up to its total, as when a block expires and moves every later entry up a place, is read once more from the start, and one that changes again fails with an error that says so.

### System settings: `region`, `notification`, `configbackup`, `power`, `indexing`, `universalsearch`, `resourcemonitor`, `support`, `upgrade`

The system packages, each with `methods.go`, `<family>.go` and a contract, and `write.go` when it writes:

| Package | APIs (version used) | Methods | Notes |
|---|---|---|---|
| `region` | `SYNO.Core.Region.NTP` (`get` 2, `set` 3, `listzone` 1), `.NTP.DateTimeFormat` (1), `.NTP.Server` (1), `.Language` (1) | get, set, listzone | DateTimeFormat `set` wants both formats (5701 for one); Language is written whole. NTP `set` wants `{enable_ntp, server, timezone, date_format, time_format}` (5701 otherwise) and keeps only the first of several comma-separated servers. The formats are owned by `synology_region`; `synology_time` reads them again under the `dsm.Serialize` key `SYNO.Core.Region.NTP` and sends them back. `get` also answers the clock (`date`, `hour`, `minute`, `second`, `now`, `timestamp`), never sent back. `sync` is never called. A reply without a field reads as null; `SetTime`, `SetFormat` and `SetLanguage` refuse a group with a field missing, and nothing is sent |
| `notification` | `Mail.Conf` (2), `Push.Webhook.Provider` (2), `Advance.FilterSettings` (2), `Advance.FilterSettings.Template` (1), `Advance.Variables` (1) | get/set; list/create/set/delete | Mail `set` needs the whole form (4600 for part of it), so `SetMail` refuses a form with a field missing. Webhook `create` answers no data: the id is found by name in `list` (`{count, list}`, count checked); `list` echoes the URL and headers; of these only the Content-Type and the body are modelled. A webhook create or rename holds `dsmnotification.WebhooksLock` from the list before it to the list that confirms it. A webhook's `req_param` reads back exactly as sent for `chat` and `teams` webhooks, with a body and empty, after create and after set; a custom `get` webhook lists `req_param` as "". Template `create` answers `{template_id}`; a taken name answers 4732; template `get` answers the FilterSettings events with `enabled`. A template `set` changes only the events its `settings` name, and one naming a tag DSM does not know answers success and stores nothing, so the provider's set, which names only the FilterSettings events, leaves any other event a template holds as it was. Webhook ids (`profile_id`) and template ids are not reused: after the newest ids are deleted, the next create gets the next number |
| `configbackup` | `SYNO.Backup.Config.AutoBackup` (1; `get` v2 answers 103) | get | `pwd` and `myds_account` are dropped while decoding |
| `power` | `SYNO.Core.Hardware.PowerRecovery` (1), `.Hibernation` (1), `.FanSpeed` (1), `.Led.Brightness` (1) | get, set; Led.Brightness also get_static_data | Hibernation partial sets keep the other keys; `get` also answers the automatic power-off (`auto_poweroff_enable`), which the provider does not manage. PowerRecovery `get` answers a `wol` list of ports; a write sends `wolN` for each port of that list back unchanged, as DSM's form does. A virtual DSM answers 3741 to turning power recovery on. A virtual DSM has no fans or LEDs: FanSpeed `get` answers success with no data, and Led.Brightness `get` and `get_static_data` answer 3790. The shape on a NAS that has them comes from DSM's UI code, unrecorded: FanSpeed `get` gives `dual_fan_speed` with `cool_fan` and `fan_type`, from which the form offers its modes, and `set` takes `dual_fan_speed`; Led.Brightness `get` gives `led_brightness` and `schedule`, `get_static_data` the slider's `min` and `max`, and `set` takes `led_brightness` with the schedule, which the provider sends back as read |
| `indexing` | `SYNO.Core.MediaIndexing.IndexFolder`, `.Scheduler`, `.ThumbnailQuality` (1) | get, set | IndexFolder `set` takes the whole list `{folders: [{name, path, types, default}]}`; `get` adds `exist`. Scheduler `set` takes `{mode: "always"}` or the whole schedule; `week` is seven booleans, Sunday first. DSM keeps and answers the days and hours also while the mode is `always`. A folder entry without its name, types or default flag still reads, and is marked (`Folder.Missing`); no list is written while DSM's reply has one (`CheckFolders`) |
| `universalsearch` | `SYNO.Finder.FileIndexing.Folder`, `SYNO.Finder.Settings` (1) | list/add/set/delete; get/set | Paths are NAS paths (`/share/folder`). `add` of an indexed folder answers 901; `delete` of one not indexed answers 502. An edit (`set`) sends back the `privileged` flag, `owner` and `group` DSM lists for the folder, as DSM's form does. Settings `set` takes the user settings as one `data` object |
| `resourcemonitor` | `SYNO.ResourceMonitor.Setting`, `.EventRule` (1) | get/set; list/set/delete | A rule's id is the string `<type>_<service>_<resource>_<severity>` (such as `0_general_0_0`); `set` without id creates, and 6106 answers a second rule for the same id whatever its threshold. `list` also answers `hash` and `support_internal`. The resource codes are 0 for the CPU, 1, 2 and 3 for the load over 1, 5 and 15 minutes, 4 for memory and 11 for the GPU; reading a rule back proves that DSM keeps the code, not what it measures. DSM stores thresholds its UI does not offer. DSM keeps the rules as one list: rule writes hold `dsmresourcemonitor.RulesLock` from the read before them to the read that confirms them |
| `support` | `SYNO.SupportService.Setting` (1; `get` v2 answers 103), `SYNO.Core.SupportForm.Service` (1), `SYNO.Core.DataCollect` (1) | get, set | SupportForm `set` takes `enable_support_channel` alone and keeps the debug switches. SupportService `set` of the value DSM has answers 10002, so the provider never sends one |
| `upgrade` | `SYNO.Core.Upgrade.Setting` (4) | get, set | `get` answers `{autoupdate_type, schedule: {week_day, hour, minute}, smart_nano_enabled}`; `set` takes `autoupdate_type`, `schedule` or both, keeps the one it is not sent, and accepts the values DSM already has. A schedule is taken only whole (100 for part of one), so a change to part of it sends the rest as read under the lock `SYNO.Core.Upgrade.Setting`; `week_day` is days 0 (Sunday) to 6 joined with commas, stored sorted. `smart_nano_enabled` is not in the Update Settings dialog and is never sent. `synology_dsm_update` names the policies after the dialog's labels, `important` (`hotfix-security`), `latest` (`hotfix`) and `notify`, because DSM's `hotfix` reads as the narrower choice but installs every update; a configuration with DSM's names is refused. The family never calls `SYNO.Core.Upgrade` or its `.Server`, `.Server.Download`, `.Patch`, `.PreCheck` or `.AutoUpgrade` APIs, which check for, download, install or cancel updates |

Write guard: every settings `set` is `Settings: true`. `Mail.Conf set` checks `smtp_info.server` as an optional documentation address, so a test can point mail only at a documentation address. Webhook and template writes check the name (a name) and the id (a seen id; every `list` registers ids). Universal Search folder writes check `folder[].path` and `path[]` as NAS paths, depth 2. IndexFolder `set` checks `folders[].path` as optional NAS paths. EventRule writes are `Settings: true`, since rules have no name.

## Resource patterns

### Lifecycle

| Operation | Steps |
|---|---|
| Create | Read by natural key; an existing object is an error that points to an import block. Write. A refusal, DSM's "name taken" code included, saves nothing. An unknown outcome is read once, never sent again (see below). On success, read DSM until the object appears; an object that reads back differently from the configuration is saved with an error, which taints it |
| Read | Find by natural key. Absent: leave state, or hold it (see below). Listed with a different binding ID: an error, "replaced outside Terraform", whose detail names the exits. Otherwise write what DSM holds to state and identity; after an import, a null `deletion_protection` becomes true |
| Update | Set state to the prior state first, so an error keeps the prior state, not the plan. Read DSM fresh; an absent or replaced object is an error. When DSM has nothing to store, as when only `deletion_protection` changed, update state only. Otherwise write, settle, and write the observed object to state |
| Delete | Refuse a protected object. Read DSM fresh: absent means done. Check the binding ID; `synology_share` requires a known UUID that matches, because deleting it destroys data. Write, then settle |

A read-back budget bounds how long a resource waits for DSM to show a write: the service package's `readBackBudget`, or for a resource built on the shared settings engine its `settingsgroup.Def`'s `Budget`, the engine's own `readBackBudget` when it sets none. It is 30 s for most; 60 s for shared folders and their permissions, iSCSI, `synology_terminal` (its writes restart sshd), `synology_time` and the file-service resources other than the four below; 90 s for the SMB, NFS, AFP and FTP services, whose writes restart them; 2 minutes for certificates, whose writes may restart DSM's web server. Deleting an iSCSI LUN waits up to 5 minutes, and a package operation as long as the resource's `timeouts` allow. Container projects also wait up to 10 minutes for a build DSM is running, and other background work has a budget of its own: a shared folder's compression or copy-on-write change (`timeouts.update`, 10 minutes by default), File Station moves and recursive deletes (30 minutes), an MD5 task (60 s). Read-backs take their budget through `kit.ProviderData.Budget`, so tests replace it through `provider.WithReadBackBudget`.

### Converge and Settle

`kit.Converge` runs a check until it reports done, fails, or the budget runs out. It waits 0.5, 1, 2 and 4 s, then every 5 s; the last wait ends with the budget, and one more check follows it; a budget of zero checks once. A transient read error (`client.Transient`) is tried again within the budget and returned only if it is the last answer; any other error ends the wait. When a create DSM acknowledged cannot be read back, nothing is saved, and the error (`kit.CreatedUnread`) says to import the object. `kit.Settle` confirms a write that was sent:

| Write result | Read-back | Diagnostic |
|---|---|---|
| Success | Until done or the budget runs out | None; or "DSM accepted the change, but did not show it" |
| An error `AlreadyDone` accepts, such as DSM's "no such object" on a delete | Until done or the budget runs out | None when done; otherwise the write's error |
| Unknown outcome | Until done or the budget runs out | "DSM reported an error, but the change took effect" (warning) when done; otherwise the write's error |
| Refusal | Once | The same warning when done; otherwise the write's error |
| The read-back fails | | "Reading DSM after the change", after the write's own error when it had one |

`synology_share_permissions` reads back with `Converge` after its last write, and a failed write is read once, so that state follows DSM; when that read shows the configured policy, the write's error is a warning. `synology_filestation_file` reads the file instead and compares it, byte for byte or by DSM's MD5 digest ([File content](#file-content)).

### Unknown outcomes and tainting

A create whose outcome is unknown is never sent again. The resource reads DSM once:

| Resource | Object found | Object absent |
|---|---|---|
| `synology_group`, `synology_user`, `synology_share`, `synology_filestation_folder` | Saved to state with a "reply was lost" error, so Terraform records it as tainted; the error says how to keep it (`terraform untaint`) or remove it | Error; nothing saved |
| `synology_filestation_file` | Content matches: saved, with a warning. Content differs: saved with an error, so it is tainted | Error; nothing saved |
| `synology_container_project` | In the configured folder: saved with a "reply was lost" error, so it is tainted. A create whose build worked but whose final read returned an error is saved with a warning, not tainted; a final read that gets an answer without the project, or with another project under its name, is an error and taints it, and so is a create DSM acknowledged that cannot be read back | Error; nothing saved |
| `synology_filestation_cloud_init`, `synology_filestation_iso` | As `synology_filestation_file` | Error; nothing saved |
| `synology_filestation_iso_mount` | Saved with a "reply was lost" error (tainted) | Error; nothing saved |
| `synology_filestation_sharing_link` | Exactly one new link on the path: saved with a "reply was lost" error (tainted). A link DSM's answer named, but its list could not confirm, is saved tainted too | Error that says a link may exist |
| `synology_container_image` | `pull_start` is never sent again; the list decides whether the image arrived. For a re-pull, which the list cannot confirm, a failed pull or a lost `pull_start` is an error, and the prior `pull_triggers` stay | Error; nothing saved |
| `synology_package` | The install is never sent again; DSM listing the package is a warning, not a taint, because the id is Synology's. One still installing when the wait ends is saved with a warning too | Error that points to an import block; nothing saved |
| `synology_task_scheduled_script` | Creates run one at a time, and the one new id of the name since the list read before the create, whose task shows what was sent, is taken for the task; a create whose read-back failed after DSM showed the task is saved tainted, with the error | Error; nothing saved, and the error names the id to import the task by (`id = "<n>"`) |
| `synology_task_triggered_script` | A create answered 117 (busy) is read once: saved, tainted, only when DSM holds exactly what was sent | Error; nothing saved |

A tainted object plans as a replacement. With `deletion_protection` on, the replacement stops at the delete, and the error says so. Without it, and for resources that have no `deletion_protection`, such as a file, the next apply replaces the object.

`synology_user` writes `password_wo_version` to state only after DSM acknowledged the write that carried the password. Otherwise the prior version stays, with the error "The password may not have changed", and the next apply sends the password again. A create whose reply was lost, saved tainted, saves no version either, so an untainted user gets its password again with the next apply. `synology_container_registry` and `synology_fileservice_rsync_account` (both also for a lost create), `synology_notification_webhook`, `synology_filestation_sharing_link` (an edit that carried the password and returned an error), `synology_certificate` (an import whose reply was lost into a certificate DSM listed the same before) and the resources of the shared settings engine (`synology_notification_mail`) treat their secret versions the same way. `synology_snmp` saves a new version only when the write that carried the secret returned no error: a write DSM did not act on ends the apply with the write's error and "SNMP secret not changed", and one answered busy or with a lost reply with "SNMP secret not confirmed", also when the rest of the write took effect. The script tasks take the planned script mode and `script_wo_version` only once DSM shows the script sent ([Script tasks](#script-tasks)).

### Protection and built-ins

| Resource | Destroy | Plan-time refusals |
|---|---|---|
| `synology_group` | `deletion_protection` (default true) | Renaming |
| `synology_user` | `deletion_protection` (default true) | Creating without a password; renaming; a password change without `password_wo` |
| `synology_group_members` | Forgets the members and leaves DSM as it is, with a warning | |
| `synology_delegated_roles` | Removes the roles; for a principal replaced outside Terraform, leaves the new one's roles as they are | A role DSM does not have |
| `synology_app_privileges` | Forgets the rules, the `everyone` rule included, and leaves DSM as it is, with a warning | Addresses not in the form DSM stores; at apply, an application DSM lists for other than local accounts only |
| `synology_speed_limit` | Turns the limit off; for a principal replaced outside Terraform, leaves the new one's limit as it is | Negative limits |
| `synology_share` | `deletion_protection` (default true), except while the missing marker is set | Renaming; moving to another volume |
| `synology_share_permissions` | Forgets the policy and leaves DSM as it is, with a warning | |
| `synology_share_nfs_privileges` | Saves an empty rule list | |
| `synology_quota_user`, `synology_quota_group` | Sets the quota to 0 | None |
| `synology_acl` | Forgets the ACL and leaves DSM as it is | None |
| `synology_filestation_folder` | `deletion_protection` (default true); only an empty folder is deleted unless `force_destroy`; a folder that holds a mount point (any `Mount.List` entry, ISO or remote, whose mount point lies in the folder's real path; a failed read of the mounts refuses too) is never deleted recursively. With `force_destroy` and protection off, the destroy plan warns with the entry count | A move into the folder's own subtree |
| `synology_filestation_file`, `synology_filestation_cloud_init`, `synology_filestation_iso` | Deletes the file | None; a `path` change moves it in place |
| `synology_filestation_iso_mount` | Unmounts; the folder and the image stay | `source`, `mount_point` and `auto_mount` replace |
| `synology_filestation_sharing_link` | Deletes the link | `path` replaces |
| `synology_container_project` | Deletes the project | Changing `name` or `path` replaces the project |
| `synology_container_network` | Refused while containers the resource does not manage are connected, naming how many and which (a compose project destroyed earlier in the same apply frees it); managed ones are detached first | Every setting but `containers` replaces, and a replacement warns while unmanaged containers are connected |
| `synology_container_registry` | Deletes the entry | None; an update of an entry DSM ships, such as Docker Hub's, is refused at apply, because the write would also send its mirrors as off |
| `synology_container_image` | `deletion_protection` (default true); refused while a container uses the image | |
| `synology_package` | `deletion_protection` (default true); `ctl_uninstall: false`, packages with an uninstall wizard and packages others depend on are refused | A changed `name` replaces; a changed `volume` is refused; `running` on a package that cannot start |
| `synology_certificate` | `deletion_protection` (default true); refused at apply time while it serves services | Deleting a certificate that still serves services |
| `synology_certificate_service_binding` | Moves the service back to its original certificate (`restore_on_destroy`, default true) | Moving a service DSM marks not settable |
| `synology_appportal_reverse_proxy` | Deletes the rule | None |
| `synology_appportal_access_control_profile` | Refused at apply time while a rule or application uses it | |
| `synology_appportal_application` | As every settings resource | |
| `synology_iscsi_lun` | `deletion_protection` (default true); a LUN a target presents is deleted with its mapping | Renaming; moving to another volume; shrinking |
| `synology_iscsi_target` | Deletes the target, also while an initiator is connected; it has no protection | Renaming |
| `synology_task_scheduled_script`, `synology_task_triggered_script` | Deletes the task. Deleting a triggered task others depend on warns. A triggered task of another operation type is never changed or deleted | An `owner` that spells `root` in another case or with surrounding spaces; `name` and `event` replace a triggered task |
| Settings resources | Forget the group and leave DSM as it is | |

`ModifyPlan` checks destroy plans of the resources with `deletion_protection`, and Delete checks again. A refused rename is an attribute error at plan time, never a replacement: replacing a group or user drops every permission that names it, and replacing a shared folder loses its contents. A `path` change on a folder, file or image is an in-place move ([Moves](#moves)). `share` on `synology_share_permissions` plans a replacement, which forgets the policy on the old shared folder and applies it to the new one.

`synology_filestation_folder` counts a folder's entries before deleting it and refuses one that is not empty unless `force_destroy` is set; DSM refuses a non-recursive delete of a folder with contents too (code 900). With `force_destroy`, the folder goes through `Delete.start` (recursive), into the shared folder's `#recycle` when its recycle bin is on. A reverse proxy source and a profile name another object has are checked in Create for a new object, not in `ModifyPlan`, because at plan time an object the same apply replaces still holds the name; for an existing object they are checked at plan time and in Update. A certificate that still serves services and an access control profile still in use are refused in Delete only, so that one destroy of a binding and its certificate, or of a rule and its profile, completes. A binding whose service DSM does not list yet, such as a rule made in the same apply, is checked again in Create.

### Holding while unavailable

A shared folder can drop out of DSM's list while its volume is degraded or unmounted, and File Station then reports every path under it missing. The provider holds such objects instead of forgetting them, but only those it has seen before, which it knows from an attribute only a read fills in:

| Resource | Held when | Behaviour |
|---|---|---|
| `synology_share` | Protected, UUID known, and absent from the list | Read keeps state, sets the `missing` marker in private state and warns. With `deletion_protection = true`, every plan fails and names the exits. Setting it to false plans a replacement (`RequiresReplace` on `deletion_protection`) whose delete finds nothing and whose create makes a new, empty shared folder. Removing the resource, or a `removed` block, forgets it. A read that finds the folder again clears the marker; a delete planned while it was missing is refused if it is back |
| `synology_share_permissions` | `share_uuid` known and the shared folder absent | Read keeps state unchanged and warns |
| `synology_filestation_folder`, `synology_filestation_file` | `real_path` known, the path missing, and the shared folder's root missing too | Read keeps state unchanged and warns; Delete is refused until the shared folder is back |
| `synology_share_nfs_privileges`, `synology_quota_user`, `synology_quota_group`, `synology_acl` | The shared folder's UUID known and the shared folder absent | Read keeps state unchanged and warns; a different UUID drops the resource from state with a warning |

A missing object that does not meet these conditions leaves state, and the next apply creates it again: an unprotected shared folder, a user, a group, or a folder or file whose shared folder is there. An import of a missing object fails, because it has no binding ID or real path yet.

### Permission policy

`synology_share_permissions` holds the complete set of explicit permissions on one shared folder, for local users and local groups. It is authoritative: an explicit permission the configuration does not list is removed.

| Step | Rule |
|---|---|
| Create | The shared folder must exist. The provider refuses to remove or lower a permission the folder already has, because a plan for a new resource cannot show it; an import shows it as a diff instead |
| Update | The shared folder must still carry the UUID in state. When DSM's explicit permissions differ from the prior state the plan was made against, the apply stops with "Permissions changed after the plan" instead of overwriting changes nobody reviewed |
| Both | Every configured principal must be in DSM's list. The writes follow the permission plan (lowering first, then raising) under the per-folder lock, and DSM is read until it shows the policy. After a failed write, state takes what DSM holds |
| Delete | Forgets the policy; DSM keeps the permissions as they are |

`synology_group_members`, `synology_delegated_roles`, `synology_app_privileges`, `synology_share_nfs_privileges` and `synology_acl` (its explicit entries) follow the same pattern: create refuses to remove or change what DSM already has, update stops with "... changed after the plan" when DSM differs from the prior state, and state takes what DSM holds after a failed write. `synology_group_members` binds the group's gid and its members' uids: a group or member replaced outside Terraform leaves state with a warning and the next plan manages the new one; `synology_delegated_roles`, `synology_speed_limit` and `synology_app_privileges` bind their principals the same way ([Principles](#principles)). `synology_app_privileges` writes restricting rules first, then removals, then rules that allow from everywhere, and confirms each call before the next; its create replaces the `everyone` rule DSM has when `everyone` is set, and never a rule of a user or group. `synology_media_indexing_folders` holds the complete list of indexed folders it was given, refuses a create while DSM lists other non-default ones, and stops an update that finds DSM's list changed since the plan. A folder DSM indexes by default is managed only when it is configured; the others are written back as listed. The authoritative lists of the file-service settings resources (DFS links, FTP chroot rules, Time Machine shares) refuse a create that would remove entries DSM has, and an update that would write the list while DSM's list differs from the prior state ("... changed after the plan"); the check runs under the setting group's lock, before the write. A list with an entry the provider cannot read is an error. A reply without the chroot rules or the DFS links reads as null, and the list is then not written until DSM shows it; a reply without the Time Machine shares is an error. An update whose state lacks the list refuses to remove entries too. `synology_appportal_access_control_profile` stops an update whose name or rules differ in DSM from the prior state ("Access control profile changed after the plan"), and so do the events of `synology_notification_rule_template` (events DSM does not list among its notification events are neither shown nor changed), a configured `spaces` list of `synology_storage_scrubbing_schedule` (unset, DSM's order is kept as it is) and a configured `lun_uuids` of `synology_iscsi_target` (unset, an update plans the mapping as unknown and never writes it; a LUN DSM no longer lists does not count as a change). `containers` on `synology_container_network` is authoritative only for what a plan showed: the update refuses a container DSM lists that neither `containers` nor the prior state's `attached_containers` holds ("Containers were connected after the plan") instead of disconnecting it, and saves what DSM lists, so the next plan shows it leaving `attached_containers`.

### File content

`synology_filestation_file` keeps `content` or `content_base64` in state and refreshes them: a size DSM reports differently downloads the file; at or under 1 MiB the file is downloaded and compared; above it DSM's MD5 is compared with the state's bytes, and only a different digest downloads. A file over 16 MiB is an error rather than a download; the download itself is bounded for one whose size DSM does not report. `md5` and `size` are known at plan time for plain content; `md5` is null for the write-only forms, which are never downloaded on read. An update first compares DSM's file with the configured bytes and uploads nothing when they are equal, as after an import whose bytes moved between `content` and `content_base64`. A create reads the file back after an upload that succeeded or whose outcome is unknown, and an update after every upload; a refused create upload saves nothing. DSM replaces a file it is sent again, with a new `crtime`, so `created_time` is unknown in a plan that sends content.

### Moves

`relocate` reads both paths first, and refuses to move a folder that holds a mount point (the same `Mount.List` check as a recursive delete: a failed read of the mounts, or a folder without a real path while something is mounted, refuses too):

| Old path | New path | Action |
|---|---|---|
| Present | Absent | A rename (same folder), a move (same name), or both (`move.steps`): the move first when the old name is free in the new folder, otherwise the rename first, otherwise refused |
| Absent | Any | A parent folder's move, a lost reply, or a rename in DSM took the object away: `locate` looks at every place a move could have left it (`movePlaces`: its own name in the new folder, the planned path, its new name in the old folder; only the planned path when the folder or the name stays) and takes an entry of the object's type only where exactly one place holds one that binds (`sameObject`). At the planned path the move is done; elsewhere it is finished from there, or stops there with "Destination exists" when the planned path holds something else. More than one place binding is refused (`ambiguousError`), naming them; no binding entry with something at the new path is "Destination exists", never adopted; nothing anywhere is refused, and held while the shared folder is unavailable |
| Present | Present | Refused |

An entry binds as the object (`sameObject`) by content for files with plain content (by download or MD5) and by MD5 for images, and by `created_time` (DSM's `crtime`, kept through a rename and a move, also to another shared folder on the same volume; recorded) for folders, write-only files and write-only images (`sameCrtime`). DSM's times are whole seconds: under the object's own name, which a parent folder's move keeps, name and second bind it; under another name, the second binds only when nothing else in that folder was created in that second, and is ambiguous otherwise. Half way through a move, a content-bound object must also have its recorded second (`sameContent`).

After the steps, `Converge` reads until the object is at the new path and gone from where the steps began and, after two steps, from the place the first one made (`via`); a lost reply, a dropped task or a task that outran its 30-minute wait is decided by that read, so nothing that takes the new path while a step did nothing is taken for the object. A move that stops (refused, or with an outcome that stayed unknown) is followed by `move.stoppedAt`, which looks only where the sent steps could have left the object: where they began (bound by type and the `crtime` DSM showed before the steps), `via` once that step was sent, and the new path once the step into it was sent. A step DSM refused for a reason the provider recognises (a taken name, a missing destination folder, a move conflict) counts as not made; any other error, a failed task or a lost reply counts as possibly made. `via` and the new path were read free before the steps, so the object's type and second bind it there whatever its folder holds (a content-bound object by content at the new path, and by content and second at `via`). Exactly one holding place: the resource returns that entry, state follows it, and a warning or the error says where. More than one: none is followed, the error names them, and state keeps the old path, as it does when DSM cannot be read. Plan time refuses a move into the folder's own subtree. `MutableIdentity` is set on the folder, file and image resources, whose identity is the path. The binding values the moves need (`created_time`, `md5`) are attributes, not private state. A move to another shared folder, or of an object state has no `created_time` for, plans `created_time` unknown; an update that uploads no content returns the planned `created_time`, `real_path` and `size`, and a refresh records what DSM shows. The File Station resources' pages in [docs/](../docs/resources/) describe moves as users see them.

### Images, ISO mounts and sharing links

`synology_filestation_cloud_init` and `synology_filestation_iso` build the image at plan time ([File Station](#file-station-synofilestation)); `md5` and `size` come from it. Read takes DSM's MD5 of the file (download up to 1 MiB, MD5 task above), whatever its size, so drift plans an update that uploads again; with `user_data_wo`, nothing is compared and `md5` is null, and a change of `meta_data`, `network_config` or `vendor_data` uploads the image again, built with the `user_data_wo` the configuration holds. Import reads the digest only; the configuration then plans an in-place update that uploads nothing when DSM's image matches.

A folder, file or image is deleted only when DSM's `crtime` at the path is the `created_time` state records (`refuseAnotherObject`; either side without one passes, as a folder imported while mounted); another object there is refused and left alone. While an image is mounted on a folder, DSM shows the image root's times for it, so `observedFolder` keeps the folder's own `created_time` in state, records none for a folder first read while mounted, and drops one equal to the time DSM shows.

`synology_filestation_iso_mount`: Create checks that the mount point exists, is a folder, is not a mount point and is empty, that the image exists, and that `mountConfig.enable_iso_mount` is on; it mounts with `user_set` true (the provider never makes or deletes the folder) and reads `Mount.List` until an entry has the folder's real path and is not listed as failed (`auto_mount` `fail`); one still listed failed when the budget runs out is an error, "DSM lists the mount as failed", and saves nothing. Read matches by real path; a missing entry, or one listed as failed (with a warning), leaves state, so the next apply mounts again, without unmounting first, as DSM's File Station does; the entry's source is compared with the real path of the configured image, so that image keeps its configured path in state; for an import or another image the source is turned into a NAS path by removing the volume segment, as DSM's UI does.

`synology_filestation_sharing_link`: Read lists every link without a filter (`limit` -1; the filtered list's `total` counts every link, so it is never decoded as complete) and finds the link by id; an import knows only the path and takes the one File Station link on it. Create holds an in-process lock per client and path from its check to its create, refuses a path that already has a File Station link, then creates with every setting and the password in one call, so no unprotected window exists. A link with no protection set is public: `public` has no static default, and `ModifyPlan` plans it from `password_wo_version`, `allowed_users` and `allowed_groups` when the configuration leaves it out. Every edit sends every managed field (DSM resets the dates and access limit an edit leaves out), and the password whenever the version changes or the link becomes password-protected (DSM otherwise brings the old password back); an edit that carried the password and returned any error keeps the prior `password_wo_version`. DSM ignores an empty account list, so `ModifyPlan` reads the link and plans a replacement (`RequiresReplace` on the protection attributes) when account protection leaves `allowed_users` or `allowed_groups` unset while DSM's link lists such accounts. DSM answers an edit of a missing id with success, so the link is found first. The read-back compares protection, accounts, dates, limit and `has_password`. `status` follows DSM (a link whose path is gone reads `broken`) and plans nothing. `id` and `url` are Computed and Sensitive, and `qrcode` is never kept.

### Container projects

`synology_container_project` takes its compose file from exactly one of three sources, its mode:

| Mode | Compose file | In state | Drift shows as |
|---|---|---|---|
| `content` | Written verbatim by `create` and `update` | `content`, refreshed from DSM | A diff of `content` |
| `spec` | The object rendered to YAML (go.yaml.in/yaml/v3: sorted keys, two-space indent, integers without a fraction), written like `content` | `spec` as configured | A change of `content_sha256` |
| `compose_file` | An existing file; `create` sends back `get_share_info`'s reading of it, which keeps the bytes of a UTF-8 file (another is refused first), and nothing writes it later | Neither; only its hash | A change of `content_sha256`, which plans a rebuild |

`path` is the project folder; with `compose_file` it is the file's folder. The resource never creates folders. Three hashes describe the compose content: `content_sha256`, what DSM holds now (null while the file is missing); `built_content_sha256`, what the provider last built successfully; and `written_content_sha256`, what it last wrote. They are attributes, not private state, because Terraform drops private state with a create that fails, and a failed first build must still let the replacement remove the file the provider wrote.

| Operation | Steps |
|---|---|
| Plan | Computes `content_sha256` from the configuration in `content` and `spec` modes. With `running = true`, plans a build when that hash differs from `built_content_sha256`, when the provider will write the compose file (DSM's differs from the configuration, so what runs may be an edit someone built), when `rebuild_triggers` changed, or when the status is `BUILD_FAILED`, which only a build clears; otherwise a start when the status is not `RUNNING`, `WARNING` or `BUILDING`. With `false`, plans a stop when the status is one of those, or `BUILD_FAILED` with `built_content_sha256` set, because a failed rebuild leaves the previous containers running under that status; a write, a trigger change or `BUILD_FAILED` then set `built_content_sha256` to null, so the next start builds. Anything that reaches Update leaves `status` unknown, and in `compose_file` mode the hashes too, because the file may change between plan and apply, as when a `synology_filestation_file` in the same configuration rewrites it. A changed or unknown `path`, and a missing compose file in `content` and `spec` modes (DSM cannot `update` it), plan a replacement |
| Create | Refuses a project of that name, a missing shared folder, and in `content` and `spec` modes a folder that already holds a compose file with other content; one with exactly the configured content, such as a deleted project left, is taken. In `compose_file` mode, refuses a missing file and one DSM does not use because another name takes precedence, and compares the file's bytes with `get_share_info`'s reading of it, refusing a file that is not UTF-8 or that changed between the two reads, since `create` writes that reading back to the file. Creates, reads back until `get` shows the content, saves the project to state, then builds when `running`, and reads it once more with a budget of its own, since the build may have used up the timeout. When the build worked and that read returns an error, the project is saved with the build recorded and the error as a warning, so a healthy project is never replaced for a failed read; a read that gets an answer without the project, or with another project under its name, is an error, and the project is saved tainted |
| Read | Finds the project by name in `list`, binds its id, reads `get` for the content. An import has only the name: it is saved in `content` mode, with `running` as DSM shows it and `built_content_sha256` set to the content when the project runs |
| Update | Refuses a missing or replaced project. Waits while DSM builds it. Writes the content when it differs and saves that write to state, then builds when it wrote, the content differs from the last build, the triggers changed, the status is `BUILD_FAILED` or the project has no containers; starts a stopped one; stops one when `running = false` and DSM shows it up or `get` shows a container running. A build that fails or whose outcome is undecided keeps the previous `built_content_sha256` and `rebuild_triggers` in state, so the next plan builds again; a stop that fails or whose outcome stays unknown keeps them too, so the next plan stops again and a pending rebuild is not lost |
| Delete | Refuses a replaced project. Deletes it (DSM stops its containers). In `content` and `spec` modes, then deletes the compose file only while it holds `written_content_sha256` and no project lists the folder as its own; otherwise warns and leaves it |

A build, start or stop of the project, an operation in the code, is never sent again when its reply is lost. The resource reads the project with `get` until DSM leaves `BUILDING` (up to 10 minutes). A build counts only when `updated_at` moved since the project was read after the write, because a running project reads as running whether or not the build ran, and DSM moves `updated_at` when a build starts; then a running project is a warning and `BUILD_FAILED` a failed build. A start or stop that shows is a warning. Anything else is the operation's error, so `built_content_sha256` and the triggers keep their old values and the next plan builds again. After an operation DSM answered, it reads the project for up to 30 s: a stop is done when DSM shows no container running, and one that does not show is an error; a build or start that does not show is a warning naming DSM's status (one it is known to report, or "an unknown status"), because a container may exit by itself. A failed build is a `container.ActionError` whose message ends with the last 20 lines of `log`, each cut to 300 characters, without terminal escapes or control characters: compose's output for the user's own project, and the only diagnostic that carries text from DSM. In `compose_file` mode the output is withheld (`ActionError.Withheld`): compose's errors can quote the file, which the provider keeps out of state because it may hold secrets, so the message points to Container Manager > Project > (project) > Action log instead. Only a build answering 2201 shows the log, since a start writes none. After a failed first build, the project is saved with its status and the error, so Terraform taints it and the next apply replaces it.

### Container networks, registries and images

| Type | Pattern |
|---|---|
| `synology_container_network` | Named object bound to Docker's network id (replaced outside Terraform is refused). Every setting but `containers` forces replacement. Create refuses an existing name (any network, compose-made included), sends the IPv4 keys only with `subnet` and `gateway` (DSM ignores a subnet without a gateway), reads `list` until the name shows, and taints a network whose listed settings differ from the configuration. `containers`, when set, is the complete member list: `set` sends it, and the list is read until it matches; state takes what DSM lists, and the plan sets `attached_containers` to `containers`, so a container connected outside Terraform shows leaving it, never as managed. Delete refuses while containers the resource does not manage are connected, naming how many and which, detaches managed ones, removes, and reads until absent; a destroy is checked in Delete, not at plan time, because a compose project destroyed earlier in the same apply may free the network, and a replacement plan warns instead |
| `synology_container_registry` | Named object without an id (DSM keys entries by name). Create refuses an existing name and reads `get` until the entry matches. Writes hold one in-process lock from the read before them to the read-back. `password_wo` is sent on create and when `password_wo_version` changes; otherwise `set` sends `""`, which DSM takes as unchanged. The version reaches state only after DSM acknowledged the `set` that carried it. An update of an entry DSM ships (`syno: true`), such as Docker Hub's, is refused, because the write would turn its mirrors off without a plan showing it |
| `synology_container_image` | Identified by `repository:tag` (identity attributes `repository` and `tag`). Create refuses an image DSM already has, starts a pull, polls `pull_status` until it reports the end (`finished`, or 1202 for a failed pull) or the create timeout, then reads `list` until the tag shows; a pull that ends without the tag is an error. `pull_status` answers 117, also DSM's "busy" code, once anyone, such as an open Container Manager window, has read the reply that reported the end, so 117 never ends the wait by itself, and neither does the image list, which still shows the old image during a re-pull: after a 117 the wait ends only once `SYNO.Entry.Request.Polling` `list` no longer holds the task. A reply without data, without the `admin` list or with an empty one counts as no task, as Container Manager's UI reads it. The image list read after the wait decides the outcome. A lost `pull_start` reply is not sent again: on a create the list decides, and a re-pull fails, since the list still shows the old image. `image_id` follows the tag (refresh shows a moved tag); `pull_triggers` pulls again. Delete honours `deletion_protection` (default true), refuses while a container's image or image id matches, and reads until absent; a refused delete is read once, so an image already gone is a warning, not an error |

### Script tasks

| Resource | Identity and import ID | Notes |
|---|---|---|
| `synology_task_scheduled_script` | `id` (Int64); import ID the decimal id | Any non-empty name (DSM stored a 256-character one); `schedule` single nested object (`frequency` daily, weekly, monthly or date; `days_of_week`, `weeks_of_month`, `date`, `date_repeat`, `hour`, `minute`, `repeat_every_minutes`, `repeat_every_hours`, `repeat_until_hour`); exactly one of `script` and write-only `script_wo` with `script_wo_version`; `notification {emails, only_on_error}`; no deletion protection, a task holds no data. The id is bound and the name and type checked on every read, update and delete; create refuses a name a scheduled task has, although DSM allows it |
| `synology_task_triggered_script` | `name` | Name without `][` (the dependency encoding); `name` replaces the task, `event` changes in place; `depends_on_tasks` ordered list; the owner is looked up in `SYNO.Core.User` `list` |

Plan-time validation runs the encoder's rules: the words and the date of the schedule, a repeat that does not end before its first hour, and a scheduled task's script up to 8192 bytes, checked again right before each write (a script known only at apply). An empty `days_of_week`, `weeks_of_month` or `date` is refused (DSM keeps no empty value, so it would read back as null), and so is a notification address with surrounding spaces (DSM's list reads back trimmed). `owner` must spell `root` in lower case and carry no surrounding spaces: TaskScheduler refuses another spelling (4800), and EventScheduler stores the account's own name, which would never read back as configured. A root-owned write gets one password confirmation right before it, under the `password-confirmation` lock; root to user, delete and run use the plain API. A triggered task owned by uid 0 shows the owner `root`, whatever name DSM lists with it. Triggered tasks of another operation type are never imported, changed or deleted.

Both script resources keep a write-only script out of state (`scriptModeAfter`): after a write, state takes the planned script mode (`script` or `script_wo`) and `script_wo_version` only once DSM shows the script that was sent; until then it keeps the prior mode and version, so the next apply sends the script again. A switch to `script_wo` whose outcome is unknown drops the prior script from state, so the next refresh does not copy the new, secret script into it; a refresh copies DSM's script into state only when state holds a script already, or right after an import. When the reply to a rename of a scheduled task was lost, or DSM did not show the new name within the read-back, Update sets the `RenamePending` marker ([Private state](#private-state)); only the next Read takes the name DSM shows under the id, still checking that it is a user-defined script, and clears the marker. Update and Delete never take the name, so a plan made without a refresh cannot write to or delete another task under the id; their "replaced outside Terraform" error points to a refresh while the marker is set.

`synology_tasks` leaves `action` null for scheduled scripts, whose summary quotes the script. DSM 7.4.1 summarises a triggered script task with a fixed 19-byte label that does not quote the script (checked on the test DSM), so `action` stays as DSM shows it there. `synology_task_run` binds a literal `scheduled_task_id`; since DSM gives a new task the id of a deleted one, the resource's `id` is the reference to use.

### Test tasks

| Resource | Identity and import ID | Notes |
|---|---|---|
| `synology_storage_smart_test_task` | `id` (Int64); import ID the decimal id | A S.M.A.R.T. test of every supported drive: `type` `quick` or `extended`; `schedule` single nested object (`frequency` weekly or date; `days_of_week`, `date`, `date_repeat`, `hour`, `minute`, `repeat_every_hours`, `repeat_until_hour`); no deletion protection, a task holds no data. The id is bound and the name checked on every read, update and delete, as for a scheduled script; create and a rename refuse a name another test task has from the list, before sending: DSM refuses it too, with its code for a busy system |

A create holds the `smart-test-create` lock from the list before it to the read that names the new task: DSM's answer names none, so the task is the one of its name that was not listed before. A create whose outcome is unknown is read once, and saved, tainted, only when that task is exactly what was sent. A task that tests selected drives, an IronWolf Health test and a schedule of another shape are refused on every read, an import included: state has no form for them. Plan-time validation runs the codec's rules: the frequency, the days, the date and its repeat, and the hours and minutes of a time of day. The `RenamePending` marker works as for scheduled scripts ([Script tasks](#script-tasks)).

### Cameras

| Resource | Identity and import ID | Notes |
|---|---|---|
| `synology_surveillancestation_camera` | `id` (Int64); import ID the decimal id | Connection (`name`, `host`, `port`, `vendor`, `model`, `username`, write-only `password_wo` with `password_wo_version`, `https_enabled`), `field_of_view`, the recording stream (`resolution`, `frame_rate`, `bitrate_control`, `quality`, `constant_bitrate`), `channel`, `rtsp_protocol`, recording (`recording_file_minutes`, `pre_record_seconds`, `post_record_seconds`, `keep_days`, `keep_size_gb`, `recording_mode`, `custom_1_events`, `custom_2_events`), `enabled`, and `keep_recordings_on_destroy` |

Every write holds the `surveillancestation-camera` lock from the read before it to the read that confirms it: whether Surveillance Station keeps camera writes that overlap is not known. Surveillance Station never gives an id again, so the id alone binds the resource: a camera renamed there is the same camera, and the next apply renames it back. A camera deleted with its recordings kept (`deleted`, status 2) is gone for the resource: a read removes it from state, and a create or rename that wants its name is refused with what to do, because it still holds the name.

The settings a model's defaults fill (`channel`, `rtsp_protocol`, `field_of_view`, the stream and the custom events) are optional and computed: a create sends the ones the configuration names and reads the rest. A stream cannot be sent on create in part, so a create is followed by one write of what still differs; when Surveillance Station refuses that write, such as for a resolution the model does not offer, the camera is saved, tainted, with the error. On a change of `vendor` or `model`, `ModifyPlan` marks the unset ones unknown, since the new model's defaults are not known until they are read; on a change of `field_of_view`, the unset ones of the stream. A create whose outcome is unknown is read once: the one camera of the name that was not listed before is saved, tainted. A camera whose protocol, bitrate control or custom triggers the provider has no name for is refused on every read, an import included: state has no form for it. A schedule that differs by time of day, or one in a mode the provider does not write, such as advanced continuous recording, is refused on import only, since the apply after it would replace a schedule made by hand; on a managed camera it is drift, which `recording_mode` reads as `mixed` or `other`, names no configuration can hold, so the next apply writes the configured mode for the whole week. A plan holds one of the two only under `ignore_changes`, and a write then leaves the schedule as it is (`CameraSpec.KeepSchedule`). Destroy deletes the camera with its recordings, or, with `keep_recordings_on_destroy`, keeps it as a deleted camera.

| Resource | Identity and import ID | Notes |
|---|---|---|
| `synology_surveillancestation_time_lapse_task` | `id` (Int64); import ID the decimal id | A scheduled task that runs all week: `name`, `camera_id` (replaces the task when it changes), `enabled`, `compression_rate`, `frame_rate`, `file_minutes`, `event_rate` with `events`, `keep_days`, `keep_size_gb`, `schedule_mode`, and `keep_recordings_on_destroy` |

A time lapse create holds the `surveillancestation-time-lapse` lock from the list before it to the read that names the new task: Surveillance Station's answer names none, so the task is the one of its name that was not listed before. The create is followed by one write of what still differs, which is how a task gets no limit by days. A create whose outcome is unknown is read once, and the task of the name that was not listed before is saved, tainted. A task deleted with its videos kept is gone for the resource, and still holds its name, as a deleted camera does. A task that makes one video of a time range, and one whose frame rate or events the provider has no name for, are refused on every read, an import included: a `SaveTask` that names the type keeps the limit by days on, so the provider never sends one to an existing task. A task that runs only part of the week is refused on import only, since the apply after it would replace a schedule made by hand; on a managed task it is drift, which `schedule_mode` reads as `part_week`, a value no configuration can hold, so the next apply makes the task run all week again. A plan holds `part_week` only under `ignore_changes`, and a write then leaves the schedule out (`TimeLapseSpec.KeepSchedule`).

### Packages

`synology_package` is bound to the package id, which is DSM's id for it; there is no other id to bind, so a package uninstalled and installed again outside Terraform is the same package.

| Operation | Steps |
|---|---|
| Plan | A changed `name` replaces; a changed `volume` is refused (DSM cannot move a package); `running` on a package that is not startable is refused; destroy is refused for `deletion_protection`. Unset `running` keeps what state shows; one not known yet leaves `running` and `status` unknown |
| Create | Under the in-process Package Center lock: refuses an installed package (import it), one missing from the stable catalogue, one whose catalogue `type` is not 0 (taken for a paid one), one not from `syno`, one with `qinst: false`, one whose install queue conflicts, misses packages or holds more than the package; waits for a busy Package Center within the create timeout, then checks again that the package is not installed, and refuses a volume DSM does not offer (unset: DSM's only volume), and any volume for a system package (catalogue `install_type` `system` or `system_hidden`), which is sent the first volume DSM offers and saved with DSM's null; runs `install_check`; installs with `installrunpackage` unless `running = false`; follows the task with `status` and `list` until DSM lists the package and is not working on it; reloads the API list; starts or stops it when the result differs from `running`, and a start or stop that fails then is a warning, not a taint, since a taint would uninstall and reinstall the package (state keeps the planned `running` with DSM's status, and the next refresh reads `running` from DSM, so the next plan starts or stops it again). A task that finishes with `success: false` and leaves no package is an error with its code, and a warning when DSM lists the package anyway; a package listed in a broken status is saved with an error, so it is tainted |
| Read | Finds the package in `list`; gone is removed from state. An import is protected |
| Update | For a `running` change, waits while DSM works on the package, refuses an operation whose queue touches other packages, runs `start_check` or `stop_check`, starts or stops, and reads until `running` or `stop`. Only a configured `running` is acted on: unset, an update for another attribute never starts or stops the package, and the plan shows `status` as known after apply, since DSM may start or stop the package meanwhile |
| Delete | Refuses protection, `ctl_uninstall: false`, packages with an uninstall wizard (`is_uninstall_pages`; the wizard's answers are not sent) and a queue that would uninstall dependents; runs `uninstall_check`, uninstalls, reads until DSM no longer lists it, reloads the API list. A package that disappears while it is waited for counts as uninstalled |

`synology_package_settings` is a settings resource (group `package_center`): only `enable_dsm`, as `notify_on_desktop`, and the three automatic-update keys, as `auto_update`, are written, through a typed function, so no path can send the update channel, the email keys or per-package update lists. `auto_update` is read as Package Center's Auto-update tab reads it: `enable_autoupdate` false is `off`; otherwise `autoupdateall` true is `all`, `autoupdateimportant` true is `important`, and neither is `custom`, which updates the packages chosen one by one. A policy is written as the tab writes it, its three keys together, and the choices per package are left as DSM holds them: `off` as false, false, false (DSM keeps `autoupdateimportant` as it was); `important` as true, false, true; `all` as true, true, false; `custom` as true, false, false.

### Certificate and login portal resources

- `synology_certificate`: identity and import by id. DSM allows several certificates of one description, and so does the provider. Read compares DSM's subject, issuer, alternative names and validity with `certificate_pem`; when they differ, state's PEMs are cleared, and the next plan imports the certificate again. An import is due when the configured certificate reads differently from what DSM shows, or, while state holds the PEMs, when a PEM or `private_key_wo_version` changes; the version alone imports the same material again. Every import needs `private_key_wo` in the configuration, a change of `intermediate_pem` alone included. After an import into state, or whenever state holds no PEM, a configuration whose certificate DSM already shows plans an in-place update that imports nothing, whatever `private_key_wo_version` says: it records the version and the PEMs, and renames the certificate when the description differs; the chain is not compared, so a configured `intermediate_pem` reaches DSM with the next import. `subject_alternative_names` is planned from the PEM as DSM lists it (DNS names and IP addresses in the certificate's order, IP addresses canonical, no e-mail or URI names) and compared whatever the order ([Certificates and login portal](#certificates-and-login-portal)). Rotation is an import with the certificate's id, which keeps the id and the bound services. A lost create is found as the only new id that shows the description and the certificate; it is saved tainted, and when none or more than one does, nothing is saved. A create that cannot be read back is saved tainted too, because DSM has the certificate. Destroy is refused at plan time with deletion protection, and at apply time while services are bound (a binding destroyed in the same run moves its service away first). `is_default = true` makes the certificate the default after its import, and again when a plan finds another one is; unset, it is only read; `false` on the default certificate waits up to 2 minutes for another certificate to take over and then refuses before it writes. The old default's rename or import sends `as_default` from what it read just before, so `defaultLock` covers that read and its one write, and nothing else.
- `synology_certificate_service_binding`: identity `subscriber` and `service`, import ID `<subscriber>/<service>`. It records `original_certificate_id` at its first write and moves the service back on destroy (`restore_on_destroy`, default true), to the default certificate when the original is gone or unknown. This departs from "destroy leaves DSM as it is" on purpose: otherwise the certificate it points to could not be deleted in the same run. A binding created while its service already sat on the configured certificate records that certificate as the original; an original that is the bound certificate is no restore target, so its destroy moves the service to the default certificate instead. `display_name` is unknown in every plan that changes the binding, since the rule it names can be renamed in the same apply.
- `synology_appportal_reverse_proxy`: create finds the rule again by its source, since `create` answers no UUID. Unmodelled keys of a listed rule are carried forward on update.
- `synology_appportal_access_control_profile`: an update whose profile name or rules differ in DSM from the prior state stops with "Access control profile changed after the plan".
- `synology_appportal_application` is a settings resource per application (identity `application_id`); unlike the others, it leaves state when DSM no longer lists the application. `synology_appportal_options` and `synology_webdsm_external_access` are settings resources with import IDs `appportal_options` and `dsm_external_access`.

### Settings resources

A settings resource manages a setting group DSM keeps once, such as a file service or Auto Block. The group always exists, so nothing is created, adopted or deleted. `internal/kit` holds the parts every such resource shares, as functions; each family maps its own schema and wire format. Each settings resource's page says that a setting left unset is not managed and names its import ID, and a test-only resource in `internal/provider` exercises the helpers on their own.

| Part | Behaviour | Kit |
|---|---|---|
| Schema | Every setting is `Optional` and `Computed`. A setting the configuration leaves unset is not managed: its plan keeps the value in state, so state shows what DSM has and the plan never changes it. On create it stays unknown until the apply reads DSM. Whether a setting is configured is decided from the configuration, never from the plan | `KeepUnset()`, a plan modifier for every attribute type; `SettingsDescription(group)` ends the description |
| `id` and identity | `id` and the one identity attribute, `service`, both hold the group's name, such as `smb` | `SettingsIDAttribute`, `SettingsIdentitySchema`, `SetSettingsIdentity` |
| Import | The import ID, or the identity, must be the group's name; anything else is refused. Import writes nothing; Read fills in every setting | `ImportSettings` |
| Create and Update | Read DSM; merge the configured settings into what DSM has, as the API wants writes: the whole group, or the changed keys only; write only when something differs; then read DSM back until every configured setting shows. State is the last read, also after a failed write, so it follows DSM; the storage schedules are the exception and keep the prior state after any error. A refusal decided before the write sends nothing and leaves state as it was. Errors and unknown outcomes follow `Settle`: a refusal is read once, a lost reply is read until the budget runs out, and nothing is sent twice | `ApplySettings` with `SettingsWrite{Read, Check, Write, Shows, Lock}`; `MergeSettings` and `SettingsShow`, which the shared settings engine uses, compare by key, as JSON values |
| Read | Refreshes every setting; a setting DSM no longer returns becomes null. The resource never leaves state on its own (`synology_appportal_application` is the exception), and an API that disappeared, as when its package is removed, is an error | |
| Delete | Removes the resource from state and leaves DSM's settings as they are, without a warning; the description says so | |
| Locks | A setting group two resources write, or a write that must re-send a value it does not own, holds an in-process lock for the whole read, write and read-back | `Lock: func() func() { return dsm.Serialize(c, key) }` |

Every settings `set` descriptor is `Settings: true`, and lists `Optional` checks for any share, path or name it carries.

A resource for one of several groups of a kind takes that group's key as its identity instead of the group name: `synology_speed_limit_service` the service (`FTP`), `synology_appportal_application` `application_id`, and `synology_security_advisor_alert` `analyzer` and `label` (import ID `<analyzer>/<label>`).

Two implementations build most settings resources:

- `internal/service/fileservice` builds its family's from `spec` and `settingsResource`: a spec lists the parts (APIs) and fields (attribute, decode, encode, validation). On top of the kit's helpers it adds known-after-apply planning (`ModifyPlan` marks every unset setting of a part whose configured settings change as unknown, because DSM changes related settings itself, such as SMB's op locks and leases; otherwise `KeepUnset` would plan the old value and the apply would be inconsistent); keys a write must carry (`Group.Required` in `dsmfileservice`, added by `Write`), sent with DSM's current value read under the lock, and companions (`companion`), keys sent together because DSM resets one when the other changes; apply-time checks (`prepare`), run under the lock only when a write is due: NFS version support, and whether DSM has the shared folders Time Machine and FTP security's anonymous root name. The authoritative lists are checked by `unplannedRemoval`: a write that would remove entries no plan showed is refused, and so is any write of a list while DSM's reply lacks it. A refusal bypasses `kit.Settle`, so nothing is sent and state stays as it was. Settings compare as attribute values, not wire values, so sets ignore order and a value DSM answers in another type (a number for a flag, a string for a port) still compares equal.
- The shared settings engine, `internal/service/settingsgroup`, builds the simple settings resources from a `settingsgroup.Def` each. A `Def` names the settings (Bool, Int, String, or a set of strings or numbers), the write-only secrets (each with a `_version`), the `Read` and `Send` functions, and optionally `Check`, `Preflight`, `Validate`, a `Lock` key and a read-back `Budget`; the engine builds the schema with `kit.KeepUnset`, `kit.SettingsIDAttribute` and `kit.SettingsIdentitySchema`, and runs `kit.ApplySettings` with `kit.MergeSettings` (changed keys only). It implements `ModifyPlan`: a plan that differs from state marks every unconfigured setting unknown, because the apply's read-back fills it with whatever DSM shows then (one setting changing another, or a change made in DSM after the plan); a plan with nothing to do stays empty. `Read` may put what a write must send back, or a check must know, into a snapshot beside the settings. `Check` runs on every apply, with DSM's settings and every configured one; `Preflight` only before a write that is due, and it may read more of DSM. A refusal by either bypasses `kit.Settle`: nothing is sent, the error is reported even when DSM already shows the configured settings, and state (with the secrets' prior versions) is left as it was, or stays empty on create. A secret is sent on create and when its version changes; a write DSM did not acknowledge keeps the prior version with the error "A write-only setting may not have changed".

Other families map their groups by hand with `kit.ApplySettings`, and refuse in `SettingsWrite.Check` or `Write` what DSM would refuse or ignore; nothing is sent then, and state stays as it was. `synology_user_password_policy` and `synology_speed_limit_service` send the whole group from a fresh read merged with the configuration: the strength object with all nine keys, or both the service's policy and schedule. Strength rules read null while they are off; turning them on or off leaves the unset rules unknown in the plan. `synology_snmp` writes v1/v2c and SNMPv3 as off when the configuration turns SNMP off and leaves them unset. It needs the SNMPv3 password only while DSM holds no SNMPv3 user, and the privacy password only when the configuration itself turns privacy on; a configured password is also sent whenever its protocol turns on. When SNMPv3 turns on, its unset protocol and privacy settings are unknown in the plan. In both `synology_snmp` and `synology_user_password_policy`, a setting whose switch is left unset is written while DSM has the switch on, and refused by the apply while it is off. On the shared engine, `synology_security_autoblock` refuses in its `Check` to change attempts, window or expiry unless Auto Block is, or is being turned, on. `synology_security_dos_protection` and `synology_security_advisor_alert` hold a map: a configured map shows only its keys, an unset or imported one every key DSM has, and an empty one (`adapters = {}`, `thresholds = {}`) manages no key and stays empty in state. `synology_security_advisor` writes its baseline only when it is configured and differs, because any write of it resets the custom checklist's real-time checks. The storage schedules send both scrubbing writes in Storage Manager's order, and every `SYNO.Storage.CGI.Storage` write under `dsmstorage.Lock`; when a write is due, the scrubbing and space reclamation schedules plan the settings the configuration leaves unset as unknown, and a scrubbing `start_time` in another offset that names the instant DSM has plans nothing.

### Actions

Actions are Terraform Plugin Framework actions (`action.Action`), run by Terraform 1.14 or later from a resource's `lifecycle { action_trigger { ... } }` or with `terraform apply -invoke=action.<type>.<name>`. A family lists them in `kit.Family.Actions`; the provider implements `ProviderWithActions`, and `Configure` gives them the same `kit.ProviderData` as resources (`ActionData`). Actions keep no state; an action's error fails the apply that ran it. The family table names each action, and a test-only action in `internal/provider` also runs through `action_trigger` against the fake DSM. The rest of the provider still works with Terraform 1.11.

| Action | Steps |
|---|---|
| `synology_container_start`, `synology_container_stop`, `synology_container_restart` | Read `list` first, because a `start`, `stop` or `restart` of a missing name answers 117, DSM's busy code; refuse a missing container; leave a container already in the wanted state alone (a restart starts a stopped one); send the call (`force` on stop sends `signal` 9), and read `list` until it shows the container running, stopped, or started at a later `StartedAt`, within the `invoke` timeout (default 5 minutes). A lost reply is never sent again |
| `synology_share_recycle_bin_empty` | Finds the shared folder; `start {id}`; polls `get` until `is_cleaning` is false, up to 10 minutes (the flag is global) |
| `synology_share_permission_report` | Finds every shared folder; `export` with `<volume>/<share>/*` and the save folder's path on its volume; polls `export_status` up to 30 minutes, and stops waiting as soon as DSM reports a status other than `initializing` or `scanning`, as DSM's own dialog does; always `export_stop`, on a context of its own, so a cancelled run stops the task too; a failed task, or one DSM does not report written, is the action's error |
| `synology_task_run` | Takes `scheduled_task_id` or `triggered_task_name`, `wait` (default true), `fail_on_error` (default true) and a `timeouts { invoke }` block (default 10 minutes, `terraform-plugin-framework-timeouts/action/timeouts`). It reads the history, sends `run` once, and polls the history every 2 s, then 5 s, for a new entry that is not `running`; a lost reply is decided by the history |

### Private state

Markers live under the private-state key `synology`, as `kit.Markers`: a format version and typed flags only, never strings, so nothing secret or free-form can enter it. There are two flags: `missing`, which `synology_share` sets, and `rename_pending` (`RenamePending`), which only `synology_task_scheduled_script` sets ([Script tasks](#script-tasks)). `WriteMarkers` keeps the key while either flag is set; markers with nothing set remove it.

Nothing in state names the NAS a resource was made on: the endpoint alone decides which DSM a run reads and changes. A Synology High Availability failover or a hardware replacement puts another model or serial number behind the same endpoint, and a resource tied to them would refuse every run after one. Releases up to v0.6.0 kept such a binding, a digest of the model and serial number under the private-state key `synology_nas`, and refused a resource whose digest differed. The provider no longer reads or writes that key, so state those releases wrote carries it unused (`TestReleasedNASBindingIsIgnored`).

### Import and identity

Every resource has a resource identity on its natural key, which is also the import ID; a key of several attributes is joined with `:` or `/` in the import ID:

| Resource | Identity and import ID |
|---|---|
| `synology_group`, `synology_user`, `synology_share` | `name` |
| `synology_group_members` | `group` |
| `synology_delegated_roles` | `principal_type` and `name`; import ID `user:alice` |
| `synology_speed_limit` | `principal_type`, `name` and `service`; import ID `user:alice:FTP` |
| `synology_app_privileges` | `app_id` |
| `synology_share_permissions`, `synology_share_nfs_privileges` | `share` |
| `synology_quota_user`, `synology_quota_group` | `user` or `group`, and `share`; import ID `<user>:<share>` or `<group>:<share>` |
| `synology_acl` | `path` |
| `synology_filestation_folder`, `synology_filestation_file`, `synology_filestation_cloud_init`, `synology_filestation_iso` | `path`; an import ID that is not a valid path is refused |
| `synology_filestation_iso_mount` | `mount_point` |
| `synology_filestation_sharing_link` | `path`; the link's id, a bearer secret, is never an identity or import ID |
| `synology_container_network`, `synology_container_registry` | `name` |
| `synology_container_image` | `repository` and `tag`; import ID `repository:tag` |
| `synology_task_scheduled_script` | `id`, DSM's numeric id |
| `synology_task_triggered_script` | `name` |
| `synology_package` | `name`: the package id, such as `PDFViewer` |
| `synology_certificate`, `synology_appportal_reverse_proxy`, `synology_appportal_access_control_profile`, `synology_notification_webhook`, `synology_notification_rule_template`, `synology_resource_monitor_alarm` | `id`, DSM's id |
| `synology_certificate_service_binding` | `subscriber` and `service`; import ID `<subscriber>/<service>` |
| `synology_iscsi_lun`, `synology_iscsi_target` | `name` |
| `synology_fileservice_rsync_account` | `user` |
| `synology_security_autoblock_entry` | `list` and `address`; import ID `<list>/<address>`, such as `allow/198.51.100.7` |
| `synology_universal_search_folder` | `path` |
| Settings resources | `service`: the group's name, or the key of [Settings resources](#settings-resources) |
| `synology_container_project` | `name`; saved in `content` mode, compose file included. A configuration using `compose_file`, or `spec` whose rendering matches DSM's file byte for byte, switches in place without writing; another `spec` rewrites the file and rebuilds |

Import passes the ID or identity through, and Read fills in the rest. An imported user, group, shared folder, folder, Docker image, package, certificate or iSCSI LUN gets `deletion_protection = true`, and so does one whose state holds no value for it. Importing a file reads it from DSM into state: valid UTF-8 into `content`, anything else into `content_base64`. Importing an image reads its digest only.

### Validation

The table shows what `ValidateConfig` checks for some of the types; each type's page has its rules.

| Where | `ValidateConfig` checks |
|---|---|
| Provider | Endpoint shape; `ca_file` or `tls_spki_sha256` with `insecure_skip_verify`; each pin's shape; `timeout` |
| `synology_user` | `password_wo` and `password_wo_version` set together; `disabled = true` with an `expiration_date` |
| `synology_share` | Description at most 64 characters; `volume` absolute, without a trailing slash, `..` or a backslash; compression with `copy_on_write = false`; a negative `quota_mb` |
| `synology_share_permissions` | Each entry names a principal and one of `read_only`, `read_write`, `deny` |
| `synology_share_nfs_privileges` | Each `client` 1 to 256 bytes, without a space, with a usable prefix length or netmask; `access`, `squash` and `security` values; at least one flavour |
| `synology_quota_user`, `synology_quota_group` | `limit_mb` at least 1 |
| `synology_acl` | `path` a shared folder or inside one; principal type, principal, type, permissions and `applies_to` values; at most 200 entries |
| `synology_filestation_folder` | `path` |
| `synology_filestation_file` | `path`; exactly one of `content`, `content_base64`, `content_wo` and `content_base64_wo`; `content_wo_version` with a write-only form and only with it; base64 valid; content at most 16 MiB |
| `synology_filestation_cloud_init` | `user_data` or `user_data_wo` with its version |
| `synology_filestation_iso` | Label 1-16 of `[A-Za-z0-9_-]`; image paths relative, clean, at most 8 levels and 240 bytes, names at most 64 BMP characters without control characters or `* : ; ? \`; no path in both maps or below another file; valid base64; the built image at most 16 MiB (at plan time, write-only input included) |
| `synology_filestation_iso_mount` | Both paths managed paths |
| `synology_filestation_sharing_link` | At most one protection, and `public = false` needs one; the version with the password; non-empty account sets; dates exactly `YYYY-MM-DD HH:MM:SS`; access limit 1-9999, since DSM turns a larger one into 0, no limit |
| `synology_filestation_path` (data source) | A NAS path; `wait_timeout` a positive Go duration |
| `synology_task_scheduled_script`, `synology_task_triggered_script` | The schedule's frequency, days, weeks and date, no negative number and no repeat that ends before its first hour; a scheduled task's script up to 8192 bytes; a triggered task's name without `][` and its script without `%` |
| Actions | Recycle bin: a shared folder. Report: shared folder names, `save_path` a NAS path |
| `synology_container_project` | The name as compose accepts it; exactly one of `content`, `spec` and `compose_file`; `path` with `content` and `spec`, inside a shared folder; a `compose_file` DSM recognises by name, whose folder matches `path` when both are set; a `spec` that is an object |

Checks that need state or the provider's account run in `ModifyPlan`, at plan time: a user's password at create, renames, moves and destroy refusals.

### Write-only secrets

| Secret | Version | Behaviour |
|---|---|---|
| `synology_user.password_wo` | `password_wo_version` | Required to create a user. Sent on create and when the version changes; a `set` without a new password carries no password key, so DSM keeps the current one. A create whose reply was lost saves no version. Cannot be read back |
| `synology_filestation_file.content_wo`, `.content_base64_wo` | `content_wo_version` | Sent on create and when the version changes. No copy or digest is kept anywhere, so an edit made in DSM is not detected |
| `synology_filestation_cloud_init.user_data_wo` | `user_data_wo_version` | The image's digest is not kept either. Also sent, in the rebuilt image, when `meta_data`, `network_config` or `vendor_data` changes |
| `synology_filestation_sharing_link.password_wo` | `password_wo_version` | Also sent when the link becomes password-protected; DSM never shows it. An edit that carried it and returned an error (refused or a lost reply) keeps the prior version |
| `synology_container_registry.password_wo` | `password_wo_version` | Otherwise `set` sends `""`, which DSM takes as unchanged; the version reaches state only after DSM acknowledged the write |
| `synology_fileservice_rsync_account.password_wo` | `password_wo_version` | Required to create the account. The version reaches state only after DSM acknowledged the write; a create whose reply was lost saves none. Cannot be read back |
| `synology_certificate.private_key_wo` | `private_key_wo_version` | Sent with every import, which needs it configured; new certificate material is imported without a new version, and a new version alone imports the same material again. An import whose reply was lost, into a certificate DSM listed the same before, with the description unchanged, cannot be confirmed and keeps the prior version. After `terraform import`, a configuration DSM's certificate already matches records the version without importing |
| `synology_snmp.community_wo`, `.v3_auth_password_wo`, `.v3_privacy_password_wo` | Each its own `_wo_version` | A configured password is also sent whenever its protocol turns on; a version enters state only after a write without error. A write DSM did not act on ends with "SNMP secret not changed", one answered busy or with a lost reply with "SNMP secret not confirmed". DSM's clear-text community is never read |
| `synology_notification_mail.smtp_password_wo` | `smtp_password_wo_version` | Sent on create and when the version changes; a change of `smtp_username` or `smtp_auth_enabled` alone goes out without the password. A write refused before sending keeps the prior version |
| `synology_notification_webhook.url_wo`, `.headers_wo` | `url_wo_version` | Sent with every write of the webhook; a change made in DSM is not detected. A write DSM answers with an error keeps the prior version. A Content-Type header in `headers_wo` is refused for a post (`content_type` is that header) |
| `synology_iscsi_target.chap_password_wo`, `.mutual_chap_password_wo` | Each its own `_wo_version` | Sent when its version changes or its user is turned on; the plan refuses either without a configured password. DSM's list returns the passwords in clear, and they are never decoded |
| `synology_task_scheduled_script.script_wo`, `synology_task_triggered_script.script_wo` | `script_wo_version` | A `set` without a new version sends the script DSM holds. State takes the planned script mode and version only once DSM shows the script sent |

All are `WriteOnly` and `Sensitive`, read from the configuration only, and null in state.

### Diagnostics

`kit.AddError` and `kit.AddWarning` turn an error into a diagnostic. A safe error (`client.IsSafe`) is shown as it is; any other is shown as "internal error (<type>); this is a provider bug", because its text may quote a URL or a request. The one safe error that carries DSM text is `container.ActionError`, a failed build, start or stop: the end of compose's output for the user's own project, withheld for a `compose_file` project ([Container projects](#container-projects)). `kit.Problem` is an error the provider finds itself; `kit.Problemf` takes names and numbers only. The list data sources list every object, most sorted by name, and a field DSM does not return is null; none reads a secret DSM returns, such as CHAP passwords, the SNMP community or a webhook's URL.

Every resource words the same situations the same way, through shared helpers:

| Helper | Situation |
|---|---|
| `kit.ReplacedDetail` | DSM lists the name with a different binding ID |
| `kit.ProtectionDetail` | A destroy refused by `deletion_protection` |
| `kit.LostReply` | A create whose reply was lost while the object now exists |
| `kit.NotStored` | A create DSM stored differently from the configuration |

Summaries say what failed, such as "Creating DSM group" or "Reading DSM shared folder before delete". Details name the object and the way out: an import block, a `removed` block with `lifecycle { destroy = false }`, `deletion_protection = false`, or the Control Panel page to use. Errors about one attribute are attached to that attribute.

## Testing architecture

[DEVELOPMENT.md](../DEVELOPMENT.md) says how to run each kind of test.

| Kind | What runs | Against |
|---|---|---|
| Unit | Client and family tests: encoding, envelope decoding, the error model, redaction, the write guard, permission planning | Go only, or the fake |
| Offline resource | Terraform runs every resource and data source through its lifecycle and failure cases (`resource.UnitTest`) | `dsmfake` |
| Contract, offline | `Test<Family>Contract`, then `dsmtest.CheckShapes` | `dsmfake` |
| Acceptance | `TestAcc*`, contract scenarios included, only with `TF_ACC=1` | The real or virtual DSM in `SYNOLOGY_ENDPOINT` |

**Offline tests** run in parallel, each against its own fake. `acctest.Factories` builds a provider that reads its environment from a map (`provider.WithEnv`) and gives up a read-back after 1 s; `acctest.FakeConfig` points the provider block at the fake. They need no DSM, because the fake listens on the loopback interface, and `SYNOLOGY_*` variables in the shell do not reach them. With `acctest.CheckedEnv`, a test also compares the fake's replies with the pinned shapes. They run Terraform 1.12 or later, because they import with `identity` blocks; the action tests skip below 1.14. The whole offline suite takes about two minutes.

`TestSchemas` in `internal/provider` validates every resource, data source and action schema, with the test-only family added, and holds the naming and credential rules: every type is `synology_<snake_case>`; the provider block takes no attribute that looks like a credential (`passw`, `secret`, `otp`, `token`, `private`); such a resource attribute is a write-only, sensitive string, or its `_wo_version`, or a Bool or Int64, which cannot hold a secret; an action takes no such string; and every resource has an identity and import.

**The fake DSM** (`dsmfake`) answers the methods the provider calls with the replies and codes recorded from DSM, keeps its objects in memory, and fails the test on anything the provider must never send. Tests change its state the way someone working in DSM would, and inject failures: a refusal, a refusal after the work was done, a lost reply, and a success that changed nothing. It also fails a test that meets an error of its own no recording has, so what the provider does with DSM's refusals is not tested against a guess; `unrecorded` in `recorded.go` lists the exceptions. [The fake DSM](../DEVELOPMENT.md#the-fake-dsm) lists what it is strict about and its helpers.

**Contract tests.** Each DSM family has a scenario that calls DSM the way the provider does, the refusals it relies on included. It runs offline against the fake, where `CheckShapes` compares every recorded reply with the shape pinned from DSM, and live against DSM itself, so the fake cannot drift from DSM unseen. The user contract also confirms the signed-in account's password, which pins `SYNO.Core.User.PasswordConfirm`. A family whose scenario changes a setting group DSM keeps once has a separate settings contract. [Contract tests and fixtures](../DEVELOPMENT.md#contract-tests-and-fixtures) says what fails the comparison, and how shapes are recorded and pinned.

**Acceptance tests** run against the DSM the process environment names. Read tests change nothing; write tests are opt-in, touch only `tfacc-` objects they create, which the [write guard](#write-guard) enforces, and sweep leftovers; settings tests need a second opt-in and restore what they change. [Acceptance tests](../DEVELOPMENT.md#acceptance-tests) has the variables, the tasks and the sweeps.

## DSM 7.4.1 behaviour reference

These are the DSM 7.4.1-90080 Update 2 behaviours the code relies on, and what the provider does about each.

### Sign-in and transport

| DSM behaviour | Provider |
|---|---|
| `SYNO.API.Info` answers a raw form POST to `query.cgi` without a session | Bootstraps the API list with exactly that request |
| A session from Auth v6 is refused `SYNO.Core.User` `create` with 105; a v7 session is not | Signs in with v7 only |
| An account outside `administrators` signs in, and administrator calls answer 105 | Says the account must be in the `administrators` group |
| A v7 sign-in reply carries `account`, `device_id`, `ik_message`, `is_portal_port`, `sid` and `synotoken`; `device_id` comes unasked | Keeps `sid` and `synotoken` only |
| DSM checks a password before refusing an account that may not sign in: a wrong password answers 400, a right one 402 | Treats 400 to 411 as a rejected sign-in and latches it |
| 106, 107 and 119 mean the session is gone | Repeats a read after a new sign-in; reconciles a write by reading |
| Surveillance Station answers 105 now and then to its camera-scoped calls, once to one read, or to every camera and time lapse call of a session whose other Surveillance Station calls it serves | The family sends its camera-scoped reads again after 1, 2 and 3 s, the last time with 105 as a `SessionCode`, so that the client tries one fresh session; the code's meaning says to run again |
| A crashed Web API handler answers with an HTML page | `CrashError`, an unknown outcome for a write |
| `SYNO.Core.User.PasswordConfirm` `auth` v2 takes the password as a plain JSON string and answers `{SynoConfirmPWToken}`; the code for a wrong password is unrecorded | `ConfirmPassword` sends it so, never caches the token, and latches any refusal |

### Groups

| DSM behaviour | Provider |
|---|---|
| `list` returns no gid; `get` does | Reads the gid with `get` |
| `get` of an unknown name succeeds, with an `errors` entry for the name | Decides absence from `list` only |
| A duplicate `create` answers 3206; `set` or `delete` of a missing group answers 3205 | 3206 during a create is reported, never adopted; 3205 on a delete counts as done |
| `Group.Member change` acts before it answers and ignores unknown users | Checks members against the user list first |
| A group members list while a user create is being applied answers 3202 | The list is read again, up to about 30 s |

### Users

| DSM behaviour | Provider |
|---|---|
| `create` and `set` take the password as a JSON string and store it decoded, quotes and backslashes included | Sends the password as a JSON string |
| A `set` without a key keeps that field; an empty string clears it | Always sends `description` and `email`; sends `password` only when it changes |
| `delete` answers `{errors: [...]}` also when it worked | Decides by listing |
| A duplicate `create` answers 3107; `set` of a missing user 3106; `delete` of a missing user 3101 | 3107 during a create is reported, never adopted; 3101 on a delete counts as done |
| Deleting a user can remove its home folder | `deletion_protection` defaults to true |
| `set` answers success to an `expired` value it cannot read, such as `2027-01-05`, and keeps the old one | Sends `Y/n/j`; reads back; validates the date |
| `set` keeps `passwd_never_expire` true while password expiry is off | Refuses `password_never_expires = false` then, at plan time |
| `get` answers 3106 for `additional` `uid` or `2fa_status`, and matches names case-insensitively | Never asks for them; compares the returned name exactly |
| Two user creates in parallel: one answers 3112 | User, group and member writes are serialised per client |
| Deleting a user or group drops its application rules, delegated roles and speed limits, and a user's rsync account; deleting a user removes it from every group, and deleting a group removes its members, so a user or group created again under the same name has no memberships, rules, roles or limits | No sweep kind for them; the user and group sweeps clean up. The resources that belong to a principal bind its uid or gid and leave state when it is recreated |

### Delegated roles, application privileges, speed limits and password policy

| DSM behaviour | Provider |
|---|---|
| `ActionPriv set` stores unknown role ids and needs no password confirmation, although DSM's UI asks for one | Sends any role that is not empty |
| `AppPriv.Rule set` stores a rule for an `app_id` DSM does not have; the default privilege is the `everyone` rule | Takes such an application as declared; never writes `everyone` |
| `AppPriv.Rule set` stores IPv6 entries in RFC 5952 form (lower case, shortened, also under a prefix, keeping host bits under the prefix: `2001:DB8:2:0:0:0:0:7/48` reads back as `2001:db8:2::7/48`), an IPv4-mapped IPv6 address as IPv4, and IPv4 entries, masks and host bits under a mask as sent | Takes addresses only in the form DSM stores; refuses others at plan time |
| `BandwidthControl set` answers success with `results: [false]` for a row it did not store; a negative limit answers HTTP 502 | A refusal; negative limits refused at plan time |
| Two speed-limit sets in parallel: one appeared lost although both reported success (inferred from one failure before the lock and passing runs after; not probed directly) | Speed-limit, delegation and application-rule writes are serialised per client |
| `PasswordPolicy set` answers 4203 to an incomplete `strong_password` | Sends all nine keys |

### Shared folders

| DSM behaviour | Provider |
|---|---|
| A `set` without `vol_path` answers 403 | Every `set` carries the volume |
| A `set` keeps every setting it leaves out | Settings the provider does not manage, such as encryption or WORM, and optional settings left unset, are left as they are |
| A description over 64 characters answers 3300 | `ValidateConfig` refuses it |
| A duplicate `create` answers 3301; `set`, `delete` or a permission call for a missing shared folder answers 402 | 3301 during a create is reported, never adopted; 402 on a delete counts as done |
| A shared folder can drop out of the list while its volume is degraded or unmounted | Holds a protected shared folder that drops out |
| `create` takes `enable_share_cow` and `enable_share_compress` together; left out, copy-on-write is on and compression off | Sends them only when configured |
| `create` and `set` answer 3300 for compression without copy-on-write, and for a `vol_path` DSM does not have | `ValidateConfig` refuses `compression = true` with `copy_on_write = false`, the plan refuses turning compression on for a shared folder without copy-on-write, and a volume DSM does not have |
| A `set` carrying `enable_share_compress` or `enable_share_cow` answers `task_id` (`@administrators/sharemove…`); the list shows the value at once and `is_applying_settings` until DSM is done, then clears `task_id` itself | Sends them only on change, waits until the folder shows the settings with no task running; never calls `stop_move` |
| A `set` with `enable_share_cow` changes copy-on-write in place, as a background task, although DSM's dialog offers it only with a volume move | Sent when configured and different, like compression |
| `share_quota` is in MB (a 1 MB quota refuses a 2 MiB upload with File Station code 415; 4 MB takes it); the integer 0 and the string `"0"` both remove the quota | Sends integers |
| `move_status` of a finished task answers `{data: {status: "cancelled"}}`; `get_all_move_task` answers `[]` | Not used |
| `Storage.Volume` `get` answers a missing volume with 117 | Never called; volumes come from `list` |
| NFS rules are kept whether the NFS service runs or not; `save` accepts the same client twice | Keeps duplicate clients, in order |
| NFS `save` stores `client` exactly as sent: netmask form, upper-case IPv6, an address with host bits, an expanded IPv6 address and mixed-case host names all read back unchanged | Sends and compares `client` as configured, without rewriting it |
| `Share.Snapshot list` v2 with a `filter` counts the filtered items in `total` | Decodes the list with `DecodeList` under the `!hide==true` filter |
| ACL `set` on a file with every `inherit` flag true reads back unchanged; a file DSM created without a Windows ACL reads `is_acl: false`, `is_inherited: false`, with its POSIX owner, group and everyone as explicit entries | Create refuses such entries unless they are exactly the configured ones |
| A permission report's `export_status` reads `{finish: true, success: true, auto_remove: false}` without `data` once written, and `{data: {status: "cancelled"}}` after `export_stop`; DSM's dialog keeps polling only at `initializing` and `scanning` | Stops waiting at any other status; fails unless DSM reported the report written |
| Quota `set` merges; 0 is no quota; a quota for a missing principal or shared folder answers 5401 | Delete sets 0; read leaves state at 0 or 5401 |
| ACL `set` answers a `task_id` even without `acl_recur` | Waits for the task, then stops it |
| A recycle bin `start` without `id` empties every recycle bin | The family never builds one without `id` |
| A permission report's `export` answers a task whatever the paths; a NAS path or a missing folder fails the task with 3304 | Sends paths on the volume; reads the status |

### Shared-folder permissions

| DSM behaviour | Provider |
|---|---|
| `list` with `action` `enum` returns a row for every local principal of one type, with `total` | Reads both types and requires complete, unambiguous rows |
| `set` merges: principals it does not name keep their access | Sends only the rows whose access changes |
| A new shared folder has one explicit permission: `administrators` with read and write | A shared folder and a policy that names `administrators` at `read_write` can be created in one apply; a later update may leave `administrators` out |
| A `set` naming a principal DSM does not have answers 3300 | Checks principals against the list before sending |
| `is_custom` marks an advanced permission the three flags cannot express | Refuses to manage the shared folder |

### File Station

| DSM behaviour | Provider |
|---|---|
| `getinfo` answers a missing path with an entry carrying code 408, also for every path under a missing or unmounted shared folder | Checks the shared folder's root before deciding a path is gone |
| `getinfo` with `real_path` gives the path on the volume, such as `/volume1/docker/app` | Exposes it as `real_path` |
| `list` with `limit` 1 still reports the full `total` | Counts a folder's entries with one small call |
| `CreateFolder` answers 1100 with per-path code 414 for an existing folder and 408 for a missing parent; `force_parent` creates parents, and answers an existing folder with success | Reports each clearly; `create_parents` sets `force_parent` |
| `Upload` reads multipart values as plain text and answers 401 to a JSON-quoted path | Sends upload fields as plain text |
| `Upload` needs the session id in the `id` cookie and answers 119 without it | Marks the method `SessionCookie` |
| `Upload` with `overwrite=false` skips an existing file and says so (`blSkip`); with `overwrite` left out it answers 414; into a missing folder it answers 408 unless `create_parents` | Always sends `overwrite`: false on create, true on update |
| `Download` returns the file as an `application/octet-stream` attachment, the bytes as uploaded, line endings and UTF-8 included | Compares every write of a file up to 1 MiB byte for byte, a larger one by DSM's MD5 |
| `Download` answers a missing file with an HTML 404 page, and downloads a folder as an archive | Decides by headers; checks a path is a file before downloading |
| `Delete` with `recursive=false` refuses a folder that is not empty with 900 | Deletes recursively only with `force_destroy`, through `Delete.start` |
| `Delete` reports success for a missing path | Confirms every delete by reading |
| Folders and files are created owned by the account that signed in | Sets no owner or mode |
| A task's `status` answers `finished` once, then 599 for that task | One status reply decides; a lost one is decided by reading |
| `MD5.start` of a missing file answers 418; `DirSize` of a missing path finishes with zeros, of a file counts the file itself, and below a missing shared folder its task ends with 408 | Checks the path exists first |
| `CheckPermission.write` writes nothing; it answers success for a folder that does not exist, and 411 in a mounted ISO | `writable` is computed only for a path that exists |
| `getinfo`'s `perm.acl.write` is true inside a mounted ISO | Writability comes from `CheckPermission.write` |
| `Rename` answers 1200 with per-path 414 (taken) or 408 (missing), 421 on a mount point | Refuses a taken name; refuses to move a mount point |
| A folder that holds an ISO mount: a recursive delete deletes what lies beside the mount, then ends in 900; a move to another shared folder copies what the mount shows and leaves the mount where it was; after a rename or a move within the shared folder the image shows at the new path while `Mount.List` keeps the old one | Refuses to move or recursively delete a folder that holds a mount point |
| `CopyMove.start` without `overwrite` refuses a taken name with 1001/1003 before moving; with `overwrite` false it finishes and skips silently (`skipstatus` `all`) | Never sends `overwrite` |
| A move into the folder's own subtree starts, then finishes with `status` `FAIL` and `errors` 1003 | Refused at plan time |
| A rename or move keeps `crtime`, also to another shared folder on the same volume (recorded); whether a move between volumes, which DSM carries out as a copy, keeps it is not known; an overwriting upload gives the file a new `crtime` | Binds folders, write-only files and write-only images by `created_time`; plans it unknown when content is sent and for every move to another shared folder |
| A recursive delete with the recycle bin on moves the content to `#recycle` | Documented on `force_destroy` |
| A sharing link's URL is `https://<host>:<port>/sharing/<id>` | `id` and `url` sensitive; identity by path |
| `Sharing.create` takes every setting and the password in one call; a second create on a path makes a second link | One managed link per path; no unprotected window |
| `Sharing.edit` resets `date_available`, `date_expired` and `expire_times` it is not given, keeps protection and accounts it is not given, ignores an empty `protect_users` or `protect_groups` on an account-protected link, so the accounts stay, for both lists (that they stay through a change to another protection follows, but was not seen; DSM's own edit dialog leaves an empty list out of its request, so it cannot empty a list either), keeps a password while the link is account-protected and restores it when switched back, and answers success for an unknown id | Sends every field; sends the password on a switch to password protection; plans a replacement when account protection would empty a list DSM's link holds; finds the link first |
| `Sharing.delete` of an unknown id answers 401 | Counts as done after a read |
| `Sharing.list` with `filter_type` reports a `total` of every link | Reads the unfiltered list |
| Deleting a shared folder leaves its links, `broken` | The test sweep deletes `tfacc-` links by path |
| A link keeps its `path` when its file or folder is renamed or moved outside the link (moved in its shared folder, or to another shared folder on the same volume); its `status` turns `broken`, and `valid` again once the path exists again | Keeps the link in state; `status` follows DSM and plans nothing |
| `mount_iso` answers no data; `Mount.List` lists volume paths; the mount point reads `mount_point_type` `iso` and mode 555, and `getinfo` reports it with the times of the image's root folder (2000-01-01T00:00:00Z for an image the provider built), not the folder's own, which are back after the unmount | Matches by real path; keeps a mounted folder's own `created_time` in state |
| `Mount.List` `get` gives `auto_mount` as `yes`, `no` or `fail`; DSM's File Station shows `fail` as an error (the mount at boot failed, and nothing is mounted), and when it loads its tree it calls `mount_iso` again for every listed ISO mount whose folder is not a mount point (read in DSM's UI code) | A mount listed as failed leaves state with a warning, and the next apply mounts again; a create DSM lists as failed is an error |
| An image can be deleted while mounted; the mount stays | Documented |
| Deleting a shared folder with an ISO mounted in it removed the mount (seen once) | The ISO mount sweep unmounts first anyway |

### Container Manager

| DSM behaviour | Provider |
|---|---|
| `create` writes `content` to the compose file the folder already has, or to `compose.yaml`; the bytes are kept as sent, line endings included | `compose_file` mode sends back the bytes `get_share_info` read; `content` and `spec` modes refuse a folder whose compose file has other content |
| A folder may hold several compose files; DSM uses `compose.yaml`, `compose.yml`, `docker-compose.yml`, `docker-compose.yaml`, in that order, whatever order the files were created in | Refuses a `compose_file` DSM does not use |
| With two compose files in the folder, `list` and `get` put compose's warning about them, split into words, before the ids in `containerIds`, `get` has `null` entries for them in `containers`, and a running project shows `WARNING` | Counts only container ids and inspected containers |
| `create` does not validate the YAML; the build fails with 2201 and the parser's message in `log` | Reports the build failure with the log's tail |
| `update` rewrites the compose file but does not rebuild; a project never built reads `STOPPED` afterwards, with no containers | Builds after every content change while `running`; builds, never starts, a project without containers |
| `build`, `start`, `stop` and `delete` are synchronous; `delete` of a running project stops it first | Per-attempt timeouts; deletes without a stop |
| `start` of a project without containers answers 2202 and writes no log; `stop` of one succeeds and changes nothing | Decides between build and start from `containerIds`; shows a log only for a failed build |
| A rebuild that fails leaves `BUILD_FAILED` with the previous containers running; `start` and `stop` act on them but keep `BUILD_FAILED` and the build's log, until a build succeeds | Builds, never starts, a `BUILD_FAILED` project; stops it by its containers' state |
| `updated_at` moves when a build starts, also one that changes nothing; a build shows `BUILDING` while it runs | Decides a build whose reply was lost by `updated_at` |
| Every write while a build runs answers 2101, and `get` shows `BUILDING` | Waits for the build to end before writing |
| `get` answers 2105 when the compose file is gone, `update` 2200, and `build` 2201 with "no configuration file provided" | Reads the file as missing; `content` and `spec` modes replace the project |
| `delete` leaves the folder and the compose file | Deletes the compose file the provider wrote while it is unchanged |
| A macvlan network in the compose file, with a fixed `ipv4_address`, builds and runs | Writes `content` verbatim |
| Network `create` with `subnet` but no `gateway` ignores the subnet and allocates one (192.168.x.0/20); without addresses it takes a 192.168.x.0/20 subnet Docker picks | `subnet` and `gateway` are set together, or both computed |
| Network `list` reports the IPv6 keys only for a network with IPv6 on, and never `disable_masquerade` | IPv6 attributes are null without IPv6; `disable_masquerade` is not offered |
| Network `remove` succeeds as a call and lists networks Docker refused under `failed` (404 for a missing one) | A non-empty `failed` is an error; 404 counts as already gone |
| Network `set` with a missing container answers 1801, applying the rest of the list | Reads the members back; state takes what DSM lists |
| Container `start`, `stop` and `restart` of a missing name answer 117 ("busy"); starting a running container and stopping a stopped one succeed | Existence decided from `list`; start and stop skip a container already in the wanted state |
| Registry `delete` of a missing name succeeds; a duplicate `create` answers 1051 | Existence decided from `get` |
| Registry `create` with sign-in details in the URL answers 101 and stores nothing | Refuses such a `url` at plan time |
| Registry `create` does not contact the registry; changing `enable_trust_SSC` does not restart Docker (a running container kept its start time) | Tested with `registry.example.com` |
| `pull_status` reports `finished: true` once and then answers 117; a pull of a tag that does not exist answers 1202 once, then 117. `SYNO.Entry.Request.Polling` `list` `{task_id_prefix: "SYNO_DOCKER_IMAGE_PULL", extra_group_tasks: ["admin"]}` lists the task under the id from `pull_start` (`@administrators/SYNO_DOCKER_IMAGE_PULL<hex>`) until someone reads the status reporting its end; a task whose end nobody read stays listed; without any task the list answers `{admin: null}` | After a 117, the wait ends once the pull-task list no longer holds the task; the image list decides the outcome |
| `create` with an existing compose file writes the content it is sent to the file; `get_share_info` reads the file as UTF-8 with invalid bytes replaced by U+FFFD, so sending that reading back rewrites a Latin-1 file; CRLF line endings and a UTF-8 BOM come back from `get_share_info` byte for byte | A `compose_file` create refuses a file that is not UTF-8 |
| `pull_status` names the repository with `docker.io/`; `list` without it | Confirms a pull by `list` on the configured repository |
| Image `delete` answers `{}`, and 1004 for an image in use or a tag DSM does not have; while the image has another tag, it only takes the named one off, also under a running container | Refuses while a container uses the image and the tag is its last; a refused delete is read once |
| Project `delete` also deletes the images the project's containers used, even an image pulled with `pull_start` before the project (seen with an image no other container used) | `synology_container_image` reads the image as gone and plans to pull again |

### Task Scheduler

| DSM behaviour | Provider |
|---|---|
| Scheduled-task ids are reused: a new task gets the id of a deleted one; names need not be unique | The resource binds the id and checks the name and type on every read, update and delete: another name or type under the id is "replaced outside Terraform". Create refuses a name a scheduled task has. A lost create reply is resolved by the one id of the name that is new since the list read before the create and shows what was sent |
| `list` gives `real_owner` "root" for an administrator's tasks, and leaves it out of every task while any triggered task exists; `run` refuses a `real_owner` other than the list's; `get`, `set` and `delete` ignore it | Id-keyed calls send the list's `real_owner`, or none; the resource keeps no `real_owner` |
| `set` writes the whole task, honours `enable` and renames in place | One `set` per update, with the script DSM holds when `script_wo` is unchanged |
| DSM stores any schedule numbers (hour 24, a 7-minute repeat, both repeats, a `last_work_hour` off the repeat grid) but turns hour -1 into 4294967295 and raises a repeat's `last_work_hour` to `hour`; refuses a monthly schedule without a week (117); normalises daily `week_day` to every day, an empty weekly `week_day` to Sunday, and a date schedule's `week_day` to every day; it acknowledges a script of more than 8192 bytes and keeps the task without it (8193 bytes in 8192 characters) or loses the task (16377 bytes); scripts up to 8192 bytes are stored byte for byte (quotes, `$`, backslashes, non-ASCII text, CRLF, trailing newlines) | Plan-time validation of the frequency, days, weeks and date, of the numbers only where DSM changes them, and of scripts up to 8192 bytes, checked again before each write (DSM's UI stops at 8192 characters). Read keeps odd numbers as they are; only an unknown `date_type` or `repeat_date` fails the read |
| A plain write of a root-owned task is refused; `.Root` writes need a token; the token was accepted twice in one session; a root task goes back to another owner, is deleted and is run through the plain API | One confirmation right before each `.Root` write; root to user, delete and run use the plain API |
| `run` starts the script in the background, also for a disabled task; the history keeps the run without saved output; exit code N ≠ 0 reads as exit type `by_signal` | `synology_task_run` takes the history before the run and waits for a new entry that is not `running` |
| EventScheduler `set`, `run` and `delete` of a missing name answer success and do nothing; `list` is complete and unpaged; `delete` drops the task from other tasks' `depend_on_task` | Absence from `list` decides; writes are read back; delete warns about dependants |
| EventScheduler stores any owner uid, event, dependency name, name (131 characters, brackets) and length of script (20000 bytes), trims the owner's name and matches it whatever its case; `set` changes the event and leaves other tasks' `depend_on_task` alone | Looks the owner up in `SYNO.Core.User` `list` and refuses a name with `][` only |
| EventScheduler `create` answers HTTP 502 (the handler fails) for an `operation` containing `%`, and stores nothing; CRLF, quotes, `$`, backslashes, non-ASCII text and trailing newlines are stored byte for byte | Refuses `%` before sending, and at plan time |

### Package Center

| DSM behaviour | Provider |
|---|---|
| The catalogue has `price` null on every package, and `type` 0 on all but `AntiVirus-McAfee`, which has 2 | Takes a `type` other than 0 for a paid package |
| A stopped package reports status `stop`, not `stopped`; a running one `running`; a package that cannot be started (File Station, system packages) reports `running` | `running` is `status == "running"`; a stop is confirmed by `stop` |
| The quick install answers `{taskid, progress}` at once; DSM downloads and installs by itself; PDF Viewer installs, starts, stops and uninstalls in about 13 s in all | Follows the task, then the list |
| `installrunpackage: false` leaves the package `stop` once installed; `true` leaves it `running` | `running = false` installs without starting; a start or stop follows only when DSM shows otherwise |
| `status` of a finished task carries `success` and `error.code`; of an unknown task, `finished: true` only | `finished` alone is not success; the list decides |
| `uninstall` of a package that is not installed succeeds | The read-back decides |
| `Setting` `set` keeps every key it is not sent, and answers `update_channel: "stable"` while `get` keeps reporting `update_channel: true` | Sends `enable_dsm` and the automatic-update keys only |
| The Auto-update tab shows *Disable auto-update* only while `get` reports `show_disable_autoupdate`, which the test DSM does | `off` is written like the other policies; untested where the option is hidden |
| A `set` of `off` (false, false, false) keeps `autoupdateimportant` as it was: true after `important`, false after `all`; `important` and `all` are stored as sent | `off` is read from `enable_autoupdate` alone |
| A default volume cannot be set on the test DSM (a Virtual DSM whose one volume holds the packages): `Setting` `set` `default_vol` and `Setting.Volume` `set` both answer 4502, `Setting.Volume` `get` 4501 (`volume_status: unknown`); clearing with `default_vol: ""` succeeds | No `default_volume` |
| A system package installed with `volume_path` `/volume1` on a DSM with two volumes is listed on no volume (its `installed_info.path` is not under `/volume…`). Package Center's script, not a recording, says how its quick install picks a volume: the `volume_path` of the `check` reply when it has one, the only volume, or none for a package whose catalogue `install_type` is `system` or `system_hidden`; otherwise it asks | A system package takes no `volume` and is sent the first volume DSM offers. `check`'s `volume_path` is not read: no DSM was recorded answering it |
| `get_queue` of start, stop or uninstall of PDF Viewer is one step | Refuses more than one |

### Certificates and login portal

| DSM behaviour | Provider |
|---|---|
| `Certificate.import` takes an Ed25519 key, a chain after the leaf in `cert`, text around the PEM blocks and a description of any length seen (256 characters) | Takes them |
| Certificate descriptions need not be unique: a second import with the same `desc` creates another certificate | Allows equal descriptions; finds a certificate by its id, and a lost create by the only new id that shows the description and the certificate |
| An import with `id` replaces the material in place; the id and the bound services stay | Rotation is an import with the id; needs `private_key_wo`, not a new `private_key_wo_version` |
| An import of a certificate nothing uses answers no `restart_httpd`; replacing one answers `restart_httpd: false`; binding a reverse proxy rule answers `restart_httpd: false` | Waits only when DSM says it restarts |
| A key that does not match the certificate answers 5514 | Checked at plan time first |
| One certificate is the default at a time: `CRT.set` with `as_default` on another moves it there and moves no service | `is_default`, one certificate at a time |
| An intermediate travels as the `inter_cert` file part; the listed issuer is then the intermediate's subject | `intermediate_pem`; a change of it alone is imported too and needs `private_key_wo`, and a refused import is reported as DSM's error (a read-back cannot tell, since the certificate's names stay) |
| Deleting a certificate that serves services succeeds, and DSM moves them to the default certificate | Refuses to delete a certificate that still serves a service, naming them |
| A reverse proxy rule appears as service `ReverseProxy/<rule UUID>`, display name its source host, `multiple_cert` and `user_setable` true, on the default certificate until bound elsewhere | `synology_certificate_service_binding` binds it |
| `CRT.list` gives no PEM, serial or fingerprint | Certificates are compared by subject and issuer common names, subject alternative names and validity |
| `CRT.list` gives `subject.sub_alt_name` as the DNS names and IP addresses in the certificate's own order (an IP address listed first stays first), the addresses in canonical text (`192.0.2.10`, `2001:db8::1`), and leaves e-mail addresses out; how it lists a URI name is not known | Builds `subject_alternative_names` from the PEM the same way, without URIs; compares DNS names and IP addresses (by value) whatever their order, and keeps state's list when only the order or form differs |
| An import into an existing certificate of a different, self-signed leaf without `inter_cert` makes DSM serve the leaf alone: the old chain is not kept. Importing the same CA-signed leaf again without `inter_cert` left DSM serving it with its CA certificate (whether DSM completes the chain from what it holds, or did not reload, is not known) | Sends `inter_cert` only with `intermediate_pem`; the chain DSM serves is never read |
| DSM's certificate pages, on `restart_httpd: true`, wait 30 seconds, then poll `CRT.list` every 3 seconds until it answers | Waits 30 seconds, then reads `CRT.list` until it answers, with `kit.Converge`'s intervals |
| Reverse proxy rule descriptions need not be unique; sources must be, compared case-sensitively, so `TFACC-x.example.com` and `tfacc-x.example.com` coexist | Takes any case and any description; refuses a source equal to another rule's |
| DSM takes a host name with a trailing dot and HSTS on an HTTP source; it refuses an underscore in a source host (4152) but takes one in the external address | Checks no more than that |
| `ReverseProxy.create` answers no UUID | Reads the rule back by its source |
| A rule may point at a profile UUID DSM does not list, and DSM deletes a profile rules still use, leaving them pointing at nothing | Does not check the UUID a rule is given, as the attribute's description says; refuses to delete a profile a rule or application uses |
| A reverse proxy rule on port 443 with its own host name shares DSM's existing listener; nginx reloads without dropping DSM's API (seen on every live run) | The acceptance tests use `tfacc-<token>.example.com` on 443 |
| `ReverseProxy.create`: a source for every host is `frontend.fqdn: null` and reads back null; `"*"` and `""` are refused with 4152; a second every-host rule on the same port is refused with 4155; a named rule on that port was taken twice and refused once (4155) | A source without a host is sent as null |
| `AppPortal.set` with `alias: null` clears the alias | `alias = ""` clears it |
| `Web.DSM.External set` with null ports clears them, and restarts nothing | `0` clears a port |
| `DDNS.ExtIP list` reports a missing external IPv6 as `0:0:0:0:0:0:0:0` | Shown as null |

### File services

| DSM behaviour | Provider |
|---|---|
| SMB `enable_op_lock: false` turns `enable_smb2_leases` and `enable_smb3_directory_leasing` off, and turning op locks back on leaves them off; turning directory leasing on without `smb3_directory_leasing_scope` sets the scope to `all` | Plans every unset setting of a group whose configured settings change as known after apply; sends the scope with directory leasing, DSM's current one while the scope is unset |
| SMB `set` with `wins: ""` clears the WINS server; a lower-case `workgroup` is stored as sent; NFS advanced `set` with `nfs_v4_domain: ""` clears the domain, and one of 511 bytes is stored, and one of 512 answers success and keeps the old domain; a packet size of six digits or more is cut to its first five | An empty value clears them; refuses a domain over 511 bytes and a packet size over 99999 |
| `FTP.SFTP set` with `enable` and the current `portnum` is accepted and changes nothing | Every SFTP write carries DSM's current port |
| SMB never empties `vetofile`: a set with `""` keeps the list | Refuses an empty `veto_files` and points at `veto_files_enabled` |
| NFS `enable_nfs_v4: false` keeps `enabled_minor_ver` | Names the version from both (`nfs3` whenever v4 is off) |
| `nfs_v4_domain`, `read_size`, `write_size` and `unix_pri_enable` are read by both NFS gets; `custom_port_enable` reads as 0/1, and DSM refuses it back as a number (2301) | Only the advanced resource owns them; sends `custom_port_enable` as a boolean |
| FTP v3 takes the connection keys (`max_conn_per_ip`, `enable_flow_ctrl`, `maxuploadrate`, `maxdownloadrate`) that DSM's UI writes through v1; `custom_port` (`low:high`) is kept while `custom_port_range` is false; an empty `ext_ip` is refused (1901) | Writes them through v3; refuses an empty external address and points at `external_ip_enabled` |
| FTP security: `list_ftp_share` does not offer a newly created shared folder; DSM refuses any other anonymous root with 1905; partial sets are taken | Refuses an anonymous root DSM does not offer, before writing |
| Time Machine: DSM does not enforce the SMB settings its page sets before SMB Time Machine; DSM drops a deleted shared folder from `time_machine_shares` | Takes `smb_enabled` as configured; refuses a shared folder DSM does not have |
| DFS links: the API takes links without a domain or LDAP join (DSM's page refuses to create them then), and without `max_rules`; `source_folder` is `\\server\share` | Writes the whole list |
| TFTP stores `root_path` without its leading slash; an empty `root_path` is refused (6013); a set without `root_path` is taken while none is stored; `FileTransfer.tftp` and `TFTP.enable_log` are separate settings; turning TFTP on without a root folder is refused (6006), yet DSM stores the flag | Shows `/share/folder`; refuses an empty root folder, and at apply TFTP turned on while neither the plan nor DSM has a root folder |
| `SyslogClient.FileTransfer set` takes `filestation` and `webdav` too; `set_level` keeps exactly the levels it is sent; levels are the strings `"0"`/`"1"`, and one key is `permission change`, with a space | Sends all seven levels |
| `SYNO.Backup.Service.NetworkBackup` answers `rsync_sshd_port` as a string; a set without `enable` turns rsync off | Always sends `enable` |
| Deleting a DSM user deletes its rsync account | The account resource plans to create it again |

### Security

| DSM behaviour | Provider |
|---|---|
| SNMP `set` without `enable_snmp` answers 2202, and so does SNMP on with neither v1/v2c nor SNMPv3, or SNMPv3 on without a stored or sent user and password | Always sends `enable_snmp`; sends a configured password when its protocol turns on |
| SNMP `set` that leaves out the passwords or the community keeps them; while SNMP is off, `set` ignores `name`, `location` and `contact`; a `set` with all three switches false keeps the SNMPv3 user, and a `set` of `enable_snmp: false` alone, sent while SNMP is already off, forgets the SNMPv3 user, protocols and the community | Plans and sends the three switches false when SNMP is turned off |
| DSM stores a community, SNMPv3 user or password longer than its page allows, an SNMPv3 password of 7 characters, and the protocols SHA256 and AES256, which its page does not offer. An SNMPv3 user with a space in it reads back garbled | Sets no upper length; keeps SNMPv3's minimum of 8 characters, the characters DSM's page allows and the protocols it offers |
| SNMP `get` answers the community in clear text; `auth_type`, `enable_privacy` and `privacy_type` appear once SNMPv3 has been configured | Keeps only whether a community is set |
| Terminal `set` with one key keeps the others; the lists are sent as the names to use. `ssh_port` is kept only from a set that leaves SSH on: one that leaves SSH off answers success, keeps the old port and checks nothing. The port is kept while SSH is off. A port another service uses answers 2403, and DSM acts on nothing in the set | Sends `ssh_port` only when configured and different; when the apply turns SSH off, sends the port first in a set of its own; refuses a port change while SSH is off and stays off |
| DoS `get` without `configs`, or naming `global`, `vpn` or an interface the model lacks (`wlan0` on a virtual DSM), answers 114 | Asks each `Firewall.Adapter` name on its own; `set` carries every eligible adapter |
| Auto Block `set` of `attempts` alone answers 5100; while Auto Block is off, DSM ignores the rest of a `set`, and `get` shows its defaults (10 attempts, 5 minutes, no expiry) | Sends the four keys together; refuses attempts, window or expiry changes unless Auto Block is (or is being turned) on |
| Auto Block lists keep an IPv4 address or subnet as sent, host bits included, and list IPv6 in lower case and shortened; an entry added to either list with `block_days` expires `block_days * 86400` s after its `record_date`; `create` with `overwrite: false` of an address the other list holds answers success and leaves it where it was; `delete` of an address the list does not hold answers 5106 | Refuses an address DSM would list in another spelling; looks the address up with `Rules get` first; reads `expire_days` back from the dates |
| DSM stores a Security Advisor schedule without weekdays, alert thresholds of 0, and an expiry for an address on the allow list | Takes them |
| Account Protection `set` with one key keeps the others, also while it is off | Sends changed keys only |
| `Firewall.Profile get` of an unknown profile answers 117, DSM's shared busy code; `Checklist list` answers any group string | Absence is decided from `Profile list` |
| An Auto Block list read page by page can change between pages: a block that expires moves every later entry up a place | A list whose pages do not add up is read once more from the start |
| `SecurityScan.Conf set` takes several days as `weekday: "1,3"` and keeps `scheduleTaskId`; the monthly report can be switched without a report location | Sends the days that way |
| A write of the baseline (`argGroup` and `SecurityAdvisor.Conf set group`), even of the baseline in force, resets the custom checklist's real-time checks (abnormal sign-in detection off, its learning period reset) | The baseline is written only when it is configured and different; the tests' restore writes it only when a test changed it |

### System settings

| DSM behaviour | Provider |
|---|---|
| NTP `set` without the formats answers 5701, and stores only the first of several comma-separated servers; a time-zone change keeps the session | Sends the formats back; `ntp_server` takes one server |
| `Mail.Conf set` of part of the form answers 4600 (the whole form without `smtp_auth` is accepted and keeps the authentication); with `enable_mail: false` DSM keeps the stored port and ignores the one sent; an account changes without a password, and `smtp_auth` with `enable: false` drops the account whatever it names | Sends the whole form; refuses a port change with mail disabled, and an `smtp_username` with authentication off |
| DateTimeFormat `set` with one format answers 5701 | Sends both |
| PowerRecovery `set` `rc_power_config: true` answers 3741 on a virtual DSM | Turning it on is tested offline only |
| A virtual DSM answers FanSpeed `get` with success and no data, and Led.Brightness `get` and `get_static_data` with 3790. What they answer on a NAS with fans and LEDs, and what their sets answer anywhere, is unrecorded (the test DSM is a virtual DSM) | `synology_power_hardware` reads both as null there and refuses either setting before sending (`Check`); the fan and LED writes are tested offline only, against the fake's hardware shape |
| From DSM's UI code: the fan form's `dual_fan_speed` radios are `fullfan`, `coolfan`, `quietfan`, `quietstopfan` (Low-power), and `highfan` and `lowfan` (3.5" and 2.5" hard disk mode) where `cool_fan` is `no`; otherwise `fan_type`'s bits (1 Cool, 2 Quiet, 4 Low-power, 8 Full-speed) pick them, without Cool and Low-power where `cool_fan` is `single`. It greys modes out while an add-in network card or failed disk temperature sensors hold the fans faster, from values `get` does not report. The LED form holds `led_brightness`, a slider over `get_static_data`'s `min` (labelled Off) to `max` (Default), 0-3 or 0-7, and a hidden `schedule` field; moving the slider calls `set_current_brightness` and leaving it `update`, which the provider never calls | `fan_speed_mode` takes those names; the apply refuses a mode the model does not offer and a level outside its range. A brightness write sends `schedule` back as `get` gave it |
| Webhook `create` answers no data; `list` echoes `target_config` with `url`, `req_header`, `req_param` | Finds the id by name; reads the body into state, never the echoed URL and headers |
| A webhook's `req_param` reads back exactly as sent for `chat` and `teams` webhooks, with a body and empty, after create and after set; a custom `get` webhook lists `req_param` as "" | The read-back compares the body DSM keeps, for every type and method the resource manages |
| Webhook ids (`profile_id`) and rule-template ids are not reused: after deleting the newest ids, the next create got the next number (webhooks 9, 10, 11; delete 9 and 11; next 12. Templates 12, 13; delete 13; next 14; delete 12; next 15) | Webhooks and templates are bound to DSM's id and their name all the same: one under the id with another name is refused as replaced outside Terraform |
| Template `create` and `set` with a taken name answer 4732, webhook ones 4682 | Refuses the name before writing |
| DSM stores a template without events, a webhook `method` of `put` and any `content_type`, none of which its UI offers | Takes them |
| A rule-template `set` changes only the events its `settings` name: a set naming one event off left the template's other enabled event on. A set naming a tag DSM does not know answers success and stores nothing (Template `get` still lists only the FilterSettings events). Whether Template `get` lists the events of a package removed since is unrecorded (a virtual DSM template never held one) | The provider's set names only the FilterSettings events, so any other event a template holds stays as it was; the fake models a template holding one |
| Finder `add` of an indexed folder answers 901; `delete` of a folder not indexed answers 502; list items carry `owner`, `group`, `paused`, `share_path_before_pause`, `volume_to_be_clean` | Never adopts |
| EventRule ids are `<type>_<service>_<resource>_<severity>` strings; the threshold is not part of the key | One rule per metric and severity |
| SupportService.Setting `set` of the current value answers 10002 | Never sends it |
| The media-indexing schedule keeps and answers its days and hours while the mode is `always` (seen in acceptance restores) | Reads them in every mode; refuses a change of them while the mode stays `always` |
| `Mail.Conf` takes SMTP authentication off, and an empty account, without a password (seen in acceptance restores) | |
| Hibernation, DataCollect and SupportForm sets keep keys they are not sent | Sends changed keys only |
| Upgrade.Setting `set` takes `autoupdate_type` or `schedule` alone and keeps the other; a set of the values DSM has, or of neither, answers success | Sends changed keys only, and a schedule whole |
| Upgrade.Setting `set` answers 100 and changes nothing for an `autoupdate_type` it does not know, an hour of 24, a minute of 60, a day of 7, an empty `week_day` or a schedule without all three keys | Refuses each at plan time |
| From DSM's UI code: the Update Settings dialog sends `schedule` only with an automatic policy, and after saving cancels any pending automatic update (`SYNO.Core.Upgrade.AutoUpgrade` and `.AutoUpgrade.Security` `cancel`). No automatic update was pending on the test DSM, so whether DSM drops one by itself when the policy becomes `notify` is unrecorded | Sends a configured schedule with any policy; never cancels an update |
| From DSM's UI code: the power-recovery form sends `wolN` for each port of the get's `wol` list; Universal Search's edit sends `privileged`, `owner` and `group` from the listed folder; the rule-template editor creates from the FilterSettings list (every event) and edits from Template `get`, sending on save only the events whose flag changed (`diffSettings`) | Sends the same keys back as DSM's forms do |

### Volumes, network and storage

| DSM behaviour | Provider |
|---|---|
| A virtual DSM's volume is its own storage space (`/dev/sdb1`); `Core.Storage.Pool list` and `Disk list` are empty. Storage Manager's scrubbing form offers storage pools on a NAS with pools (from DSM's UI code) | `available_spaces` comes from `load_info`: the storage pools, or the volumes only on a DSM without pools; pool and disk fields are read leniently |
| With the schedule on, `set_schedule_plan` stores `start_time` whatever `set_new_schedule` says, but plans the next run (`next_start_time` = `start_time`) only with `set_new_schedule` true; Storage Manager sends `set_new_schedule` only while the schedule stays on (from DSM's UI code) | Sends `set_new_schedule` true when `enabled`, `interval_months`, `start_time` or `spaces` change, as Storage Manager does; false for run-window changes only and when turning the schedule off |
| With Open vSwitch on, the interface list names `eth0` `ovs_eth0`; SAN Manager strips `ovs_` from interface names (from DSM's UI code) | `synology_network_interfaces` joins `ovs_eth0` with `eth0`'s Ethernet details and MAC |
| While `scheEnabled` is 0, DSM stores `interval` 0, `start_time` 0, `next_start_time` 0 and `run_all_time` whatever it is sent, ignores `schedule_plan` (keeping the hours it has) and ignores an out-of-range `interval` | `enabled = false` with one of those settings is refused at validation, and configuring one on a schedule that stays off by the apply; turning it off plans them as unknown; `acctest.ScrubbingSnapshot` puts a plan's hours back by writing it on (without a new schedule) and then off; before it takes the snapshot it turns off a malformed plan a killed run left on, and schedules every space again if none was |
| `set_schedule_plan` with `scheEnabled` 1 and `set_new_schedule` false stores the plan, interval, start time and option, and plans no run. With the schedule on, a `set_data_scrubbing_schedule` that changes the order does plan one, which DSM picks itself (the first of the next month, whatever the interval and the start time); later plan writes keep it until the schedule is turned off | The tests' restores use it and then turn the schedule off where it was off |
| `set_data_scrubbing_schedule` with a space DSM cannot schedule answers 117, a code the client treats as an unknown outcome. With no space scheduled it applies the empty order, and answers 117 too while the plan has no interval | Spaces are checked against `load_info` when a new order would be sent; the read-back decides whether an empty order was applied |
| `set_space_reclaim_schedule` takes `run_all_time` and an all-zero `schedule_table`; Storage Manager itself sends only `run_setting_time` and refuses an empty table | `run_all_time` restores DSM's default; an empty window with `limit_run_time` is taken |
| `BtrfsDedupe` `set_schedule_plan` takes an all-zero plan | Allowed (deduplication then never runs on its schedule) |
| Test scheduler `set` answers without data, also for a create; the names of test tasks are unique | The new task is found in the list by its name, under a lock; create refuses a taken name before sending |
| Test scheduler `set` writes the whole task: it honours `enabled`, renames in place, and keeps the `app` object as sent, so a task it created holds `id` `"-1"` there | One `set` per create and per update; the read-back never compares `app.id` |
| On days of the week DSM stores the day of the write as `date` and `repeat` 0, whatever it is sent; on a date it keeps the `week_name` it is sent | Read ignores the half of a schedule its frequency does not use, and a write sends it back as DSM has it |
| Test scheduler `get`, `set` and `delete` of an id DSM does not have answer 117, and none makes a task; `get` of `-1` answers the values of a new task | Absence is decided from the list; a delete is confirmed by the list |

### iSCSI

| DSM behaviour | Provider |
|---|---|
| A deleted LUN stays listed with `status` `deleting` for a few seconds | Delete reads back until the name is unlisted; Read and the sweep treat a deleting LUN as gone or going |
| `LUN delete` deletes a LUN a target presents, without a feasibility error | Deletes a mapped LUN; a target update accepts that its mapping went with it |
| A LUN never shrinks: `set` with a smaller `new_size` answers 18990502 | Shrinking is refused at plan time |
| A thin LUN reads `status` `normal`, `is_action_locked` false right after `create` | Create reads back until the LUN is listed and not busy |
| `Target set` and `LUN set` keep every field they leave out, CHAP passwords included; `auth_type` 0 turns CHAP off | Sends a password when its `_wo_version` changes or its user is turned on |
| Target ids are the lowest free number, so a new target reuses a deleted one's id | Target writes, mapping included, take a per-client lock, and LUN writes another; the replaced-outside check on targets is weak |
| `Target create` without an IQN answers 18990701 | `iqn` is required |
| DSM cuts what is too long without a word: a CHAP user to 63 bytes, and a description `LUN set` carries to 127; `LUN create` refuses a longer one (18990403) | Refuses either at plan time |
| A LUN's size need not be a whole number of GiB, and an IQN may have any form | Takes any size above 0 and any `iqn` that is not empty |
| `Target create` keeps an IQN's case as sent (`iqn.2000-01.com.Example:...` read back unchanged) | Refuses nothing for case |
| Target and LUN deletes need no password confirmation through the API, although SAN Manager asks for one | None needed |

## Limitations

- Accounts with 2-factor authentication are refused: 403 and 406 fail the sign-in with a clear error.
- Each configured provider signs in on its first call that needs a session. Sessions are not shared between processes or kept between runs.
- Nothing ties state to one NAS. A run through an endpoint that reaches another DSM acts on what has the same names there: only a binding ID that differs (a gid, uid or UUID) stops it, and a settings resource has none ([Private state](#private-state)).
- Only DSM 7.4.1-90080 Update 2 is tested. On another version, a method DSM does not advertise with the expected version, path and request format fails closed.
- `synology_filestation_file` manages files up to 16 MiB. With `content`, content that is not valid UTF-8 reads back with replacement characters and shows as a diff; `content_base64` keeps the bytes.
- A change made in DSM to a file managed with `content_wo` or `content_base64_wo` is not detected. Importing a file reads it into state (`content` for valid UTF-8, `content_base64` otherwise), even for a file meant for a write-only form.
- A file's or folder's owner and mode are not managed.
- Password expiry, password history, reset by email and the change-after-reset rule are not managed, and `password_never_expires = false` is refused while DSM's password expiry is off. `synology_app_privileges` manages local users and groups and, when `everyone` is set, the default privilege, which it cannot delete. DSM cannot return a speed limit to "never set".
- Shared-folder encryption, WORM, snapshots and moves to another volume are not managed. Quotas are managed per shared folder on btrfs volumes, not on whole ext4 volumes, and the provider cannot tell whether a user is a member of `administrators`. `synology_acl` never rewrites descendants and names principals by name. The NFS Kerberos flavours are untested.
- `synology_share_permissions` manages local users and groups only, names principals by name rather than by uid or gid, and refuses a shared folder where a principal has a custom permission.
- Permission writes on one shared folder are serialised across the provider processes of one user on one machine that use the same endpoint, through a lock file in the user's cache directory or, when that is unusable, in the temporary directory ([Shared-folder permissions](#shared-folder-permissions-synocoresharepermission)). Runs on other machines, as other users or through another endpoint for the same DSM are not; for them, the check that DSM's permissions still match the plan's prior state catches most concurrent changes, but not one that lands between that check and the write.
- Renaming a group, user, shared folder, iSCSI LUN or target, and moving a shared folder or LUN to another volume, are refused; do them in DSM and import the result. Folders, files and images move in place.
- `synology_container_project` keeps `content` and `spec` in state; a compose file with secrets belongs in `compose_file`. It does not manage the project's web portal; networks outside projects, registry entries and images are resources of their own. Its status follows DSM's: a project whose containers exit by themselves may never read `RUNNING`, and with `running = true` each plan then tries to start it again. A `content` or `spec` project deleted outside Terraform leaves its compose file in the folder; the next create takes the folder when the file still holds the configured content, and refuses it otherwise until the file is removed or `compose_file` points at it.
- `synology_container_network` creates bridge networks only, offers no `disable_masquerade`, and does not check a subnet against any network DSM or the operator uses. That an empty registry password keeps the stored one is taken from Container Manager's page and unverified without a private registry. Image pulls take no registry URL or credentials; standalone containers, image upgrades and prune are not offered.
- `synology_filestation_folder` deletes only empty folders unless `force_destroy` is set. Parent folders created through `create_parents` are not managed. With `create_parents = true`, DSM reports no error for a folder that already exists, so a folder that appears between the provider's existence check and its create is taken as created.
- Moves and recursive deletes wait up to 30 minutes, a fixed budget. Remote CIFS and NFS mounts are not managed. Images have no Rock Ridge, El Torito or UDF; names are at most 64 BMP characters, paths 8 levels and 240 bytes, labels 16 characters. Sharing links: DSM cannot empty a link's account list in an edit, so removing every user or every group replaces the link and changes its URL; the stored password cannot be read back.
- Script tasks other than user-defined scripts are listed, not managed; a triggered task's script may not contain `%`; a scheduled task's script is at most 8192 bytes; boot and shutdown events are never fired by the tests.
- `synology_package` installs the current stable version of free catalogue packages through the quick install only: no beta or third-party packages, wizards, uninstall wizards or upgrades. A package's licence agreement is neither shown nor accepted, and installing a package that has one is not verified. Package Center's update channel, email notifications, per-package update policies and default volume are not managed.
- Certificates are compared by subject, issuer, alternative names and validity, not by fingerprint. What DSM answers when the default certificate is deleted was never recorded. Let's Encrypt, CSRs, application ports and domains, and DSM's own ports and HTTPS settings are not managed.
- Not managed among the file services: the SMB and NFS Kerberos keytabs, NFS ID mapping, the FTP bandwidth schedule, the Shared Folder Sync server, Bonjour, and the SFTP and rsync-over-SSH ports. The TFTP root folder, the SMB veto file list and the FTP external address cannot be set empty.
- The firewall is read only. `synology_snmp` does not manage HA node names.
- Memory compression, Wake-on-LAN, automatic power-off, the LED brightness schedule, the beep settings, notification recipients and OAuth sign-in, SMS and LINE webhooks, and Resource Monitor rules on services, iSCSI LUNs and volumes are not managed.
- iSCSI LUNs are created thin on Btrfs only; host mapping, LUN snapshots, S.M.A.R.T. schedules, the per-volume deduplication switch, and bond, VLAN and Open vSwitch settings are not managed. Storage pool, drive and bond fields have not been recorded from DSM.
- `synology_dsm_update` sets DSM's update policy and schedule only: it never checks for, downloads, installs or cancels an update. DSM's own dialog cancels a pending automatic update when it saves; the provider does not, and whether DSM drops one by itself when the policy becomes `notify` is untested. The live test never chooses `latest`.
- Turning a `synology_support_access` switch on is tested offline only: the acceptance test applies the all-off baseline and never opens the DSM to Synology or sends data off it.

## Roadmap

Nothing in this section is built.

- **2-factor accounts.** Options, none chosen: one session shared by every Terraform process of a run, so a run signs in once; TOTP codes generated from a stored secret, with a cross-process guard so that no code is used twice; a DSM device token that skips the second factor; a security key through an external signer whose key never leaves its key store.
- **Shared-folder permissions.** Binding principals to their uid or gid.
- **API families**:
  - next: Let's Encrypt certificates, showing or accepting a package's licence agreement, password expiry and history, iSCSI host mapping, thick and ext4 LUNs and LUN snapshots, and registry credentials for image pulls;
  - later: firewall writes, directory join and SSO, 2-factor enforcement, DSM's OAuth service, user homes, the admin account's hardening, network settings, static routes, VPN and traffic control, DDNS records and QuickConnect, sign-in and TLS security settings, power schedule and UPS settings, Shared Folder Sync and volume moves, file versions, remote mounts, standalone containers, package feeds and update settings, provider functions, Virtual Machine Manager, S.M.A.R.T. schedules, and list resources.
- **Provider core.** The settings-resource helpers, actions, the general write guard, password confirmation, multi-file uploads and `ReloadAPIs` are built and in use. Still to build, the first the most pressing: plan-time checks against DSM's API list; one poller for DSM's long-running tasks instead of one per family; typed private-state markers for pending deletes and reconciliation; cross-process locks per host and family beyond shared-folder permissions; versioned schemas and state upgraders; a warning when DSM runs a build the provider was not tested on; one list per family per run instead of one per read; govulncheck in lint; one clear report of a non-administrator account, and a probe of narrower roles; and decoding Container Manager's build and start streams, should direct calls stop being enough.

## Licence

The provider is licensed under MIT; see [LICENSE](../LICENSE). Everything in it is written from observed DSM Web API behaviour and Synology's documentation.
