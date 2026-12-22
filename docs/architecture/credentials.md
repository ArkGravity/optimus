# Credentials

Credentials hold the secrets other features use: SSH keys (Docker hosts and Git
repositories), Kubernetes credentials (clusters and Helm), cloud keys
(inventory and GKE) and Git repositories (Docker Compose today; Helm charts and
inventories may follow). Menu: Credentials > SSH Keys, Kubeconfigs, Cloud Keys,
Git Repositories.

## Vault

- AES-256-GCM with one 32-byte master key from `OPTIMUS_VAULT_MASTER_KEY` or
  `OPTIMUS_VAULT_MASTER_KEY_FILE`, loaded before the database opens so a
  missing key fails fast. Generate it once with `optimus vault-keygen`; losing
  or replacing it makes stored secrets unreadable (no re-encryption tool).
- One cipher instance is shared by every encrypted column: credential tables,
  Helm repository passwords, Docker host passwords, Git repository tokens and
  compose application `.env` values.

## Credential types

| Type | Table | Secret material | Non-secret metadata |
| --- | --- | --- | --- |
| SSH key | `credentials_ssh_keys` | private key, optional passphrase | name, username |
| Kubernetes credential | `credentials_kubeconfigs` | kubeconfig YAML (uploaded mode) | default namespace; GKE binding (cloud key, project, location, cluster, endpoint kind) |
| Cloud key | `credentials_cloud_keys` | AWS/Aliyun AK/SK, or GCP Service Account JSON | provider, auth type, SA email, home project |
| Git repository | `credentials_git_repos` | access token (`token` auth) | name, URL, auth type, SSH key reference, username, pinned host key, last check |

- Secrets are **write-only**: list, get, create and update responses return
  metadata only, and there is no reveal or copy action. Omitting a secret
  field on update keeps the stored value.
- Uploaded kubeconfigs must not contain `exec` or `auth-provider` users; the
  check runs on save and again when a client is built, because those plugins
  would execute programs on the Optimus host.
- A Kubernetes credential in **GKE mode** stores no kubeconfig. It references a
  GCP cloud key, and the connection is built at use time from the GKE API (see
  [Kubernetes](kubernetes.md#gke-authentication)). Changing mode or target
  requires a new credential.
- Cloud keys: AWS and Aliyun use `access_key`; GCP uses
  `service_account_json`. Key material may be rotated in place; changing the
  provider is refused while cloud accounts or GKE credentials reference the key.

## Git repositories

A Git repository is a shared, reusable repository configuration that features
reference by ID; it lives here so every consumer shares one credential,
host-key pin and audit trail.

- URLs are `https` or `ssh` only and never carry embedded credentials. Auth is
  `none`, `ssh_key` (references an SSH key credential, restrictive foreign
  key) or `token` (vault-encrypted, write-only, with an optional username); a
  check constraint enforces the shape. Save probes the remote first and fails
  closed.
- **Host key pinning** (trust on first use) for SSH URLs: the fingerprint is
  pinned after the first successful contact while unset, a mismatch fails
  with `44106`, and only an explicit Re-trust clears it.
- **Git access service** (`credentials/gitrepo`: `Meta`, `Remote`,
  `Checkout`) is the only way consumers reach a repository. Each call loads
  the row, builds auth (SSH key through the SSH-key service, token through the
  shared cipher), records a `credentials.consume` audit with the caller's
  purpose (prefixed `system:` without a user actor), pins an unset host key,
  and wipes material before returning. Git operations are bounded at 60
  seconds; nothing is cached. Consumers never see tokens or keys, so they never
  reach a remote host. Compose purposes are `docker.compose.app.branch`,
  `docker.compose.app.files`, `docker.compose.app.status`,
  `docker.compose.repo_dirs` and `docker.compose.deploy`; the repository
  pages use `credentials.git_repo.{create,update,probe,test,branches}`.
- Routes under `/api/v1/credentials/git-repos`: `credentials:git_repo:read`
  (list, get, branches), `credentials:git_repo:write` (create, update, probe,
  test, re-trust; test pins on first use, so it is a write) and
  `credentials:git_repo:delete`.
- Errors: `45001` repository in use, `45002` SSH key in use by Git
  repositories, `45201` remote unreachable, `45202` authentication failed,
  `45203` branch, revision or path not found. Audit actions
  `credentials.git_repo.create|update|delete|test|retrust`; tokens are never
  returned, logged or audited.

## Consumption

- `credentials.Consumer` is the only Go API that returns decrypted material
  (`GetSSHKey`, `GetKubeconfig`, `GetCloudKey`). Callers pass a
  `purpose` string (for example `assets.region_options`,
  `credentials.git_repo.test`) and the actor via `credentials.WithActor` for
  non-HTTP work; each consumption is attributable in audit.
- Callers build clients per request or per unit of work and wipe material
  afterwards. Nothing caches decrypted secrets or SDK clients across
  operations, and nothing falls back to ambient credentials (environment,
  instance metadata, CLI configuration).
- `credentials:*:use` permissions are registered for role visibility but are
  not enforced by the Consumer; the calling feature's permission authorizes
  the use.

## Deletion and references

- Credentials are hard-deleted; the audit payload keeps a name snapshot.
- Deletion takes the credential's advisory lock and refuses while live rows
  reference it: clusters (kubeconfig), cloud accounts including disabled ones
  (cloud key, `43001`), GKE credentials (cloud key), Docker hosts (SSH key),
  Git repositories (SSH key, `45002`) and live compose applications (Git
  repository, `45001`). References from already-deleted rows are detached in
  the same transaction as the delete and its audit event. Restrictive foreign
  keys and check constraints back this up. Each in-use counter is optional at
  wiring time, so deletion stays nil-safe when a consumer module is absent.

## Decisions

- **Typed tables** instead of one generic payload table: stronger database
  typing and per-type validation; a new type means a new migration.
- **Git repositories belong to Credentials** rather than to their first
  consumer (Docker Compose): a repository is reused across features, and the
  one Git access service keeps credential handling, host-key pinning and
  audit in one place. Docker reaches it through a narrow interface, and
  Credentials never imports Docker (the in-use counter is registered at
  wiring time).
- **Typed Go seam with purpose strings** instead of a generic "get bytes" API,
  so every consumption is audited the same way.
- **Write-only secrets**: plaintext only leaves through the Consumer to a
  feature that uses it.
- **Out of scope:** master-key rotation, external KMS, per-credential ACLs,
  expiry tracking, reveal/copy, bulk import/export.
