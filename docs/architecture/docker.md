# Docker

Docker hosts reached over SSH, live image and container operations, and
GitOps-style Docker Compose applications, under Containers > Docker with
sections Hosts, Images, Containers and Compose. Operator steps (prerequisites,
compose directory, permissions) are in [Docker operations](../operations/docker.md).

## Hosts and transport

- `docker_hosts`: name, SSH address and port, Docker socket path (default
  `/var/run/docker.sock`), auth (`ssh_key` referencing an SSH key credential,
  or `password` stored vault-encrypted and write-only), username, pinned host
  key fingerprint, compose directory (`compose_root`) and the last check
  result.
- Optimus opens an SSH session per operation and speaks the official Docker
  Engine API over the forwarded Unix socket; no Docker TCP/TLS endpoint is
  used. Test connection and Save probe first; Save fails closed.
- **Host key pinning** (trust on first use) applies to every Docker host (and,
  in Credentials, to SSH Git repositories): the fingerprint is pinned after
  the first successful contact while unset, a mismatch fails with `44106`, and
  only an explicit Re-trust clears it.
- Images and containers are never stored: lists are live reads. Supported
  actions are image delete and prune, and container start, stop, restart and
  delete. The UI selects a host with `HostPicker`, which never auto-selects.
- A host referenced by live compose applications cannot be deleted.
- Permissions: `docker:environment:read` for lists and tests,
  `docker:environment:write` for host changes and image/container actions.

## Compose applications

A compose application binds a directory and branch of a Git repository to one
host and compose project name. Git is the only source of compose files.
Repositories are managed under Credentials > Git Repositories
([Credentials](credentials.md#git-repositories)); Compose reaches them only
through the Credentials Git access service, so it never handles Git
credentials itself.

### Data

- `docker_compose_apps`: repository (`credentials_git_repos`, restrictive
  foreign key; nullable only on soft-deleted rows, which are detached when a
  repository is deleted), branch, path, host, project name (unique
  per live host), vault-encrypted `.env` map with plaintext key names and an
  `env_revision`, the last deployed commit/env revision/status, runtime state
  and whether it has ever been deployed. Host and project name are immutable
  once deployed.
- `docker_compose_deployments`: action (`up`, `pull`, `down`), commit SHA,
  `remove_volumes`, status (`pending`, `running`, `succeeded`, `failed`),
  resolved services and volumes, the delivered file manifest, and capped,
  redacted output. A partial unique index allows one pending or running
  deployment per application.

### Delivery

- Optimus resolves the branch head (or a requested commit), checks it out in
  memory through the Git access service, and packs only the
  compose files in the application directory (at most 500 files, 2 MiB each,
  10 MiB total; no symlinks or paths escaping the directory). Hosts need no Git
  client or Git credentials.
- Remote commands are built only by the `internal/modules/docker/compose`
  constructors from validated tokens: a fixed allow-list of `tar` extraction
  into a staging directory, `docker compose config`, `pull`, `up -d
  --remove-orphans`, `down [-v]` and manifest file removal. There is no
  arbitrary shell.
- Files are delivered to `<compose_root>/<project>`. `compose_root` is per
  host, defaults to `<SSH user home>/optimus-compose` (detected and checked by
  Test connection) and is locked once any application may have files there.
- `up` stages files, validates with `docker compose config` (services with
  `build:` are rejected), then replaces only the previous deployment's manifest
  files and writes `.env` with mode 0600, then pulls and starts. A failure
  before replacement leaves the running project untouched. Files carry their
  commit's timestamp.
- The managed directory is never deleted recursively: runtime data from
  relative bind mounts (for example `./data`) survives deploys, `down -v` and
  application deletion. Deletion either tears down (optionally removing
  volumes, confirmed by typing the project name) or detaches, then removes
  only manifest files and `.env`.
- Deployments run asynchronously in an in-process worker that claims pending
  rows; deployments still running at startup are marked failed
  (`interrupted`). Limits: 10 minutes per deployment, 60 seconds per command
  and Git operation.

### Status

Computed on view, not polled in the background: Git head versus the deployed
commit, `env_revision` versus the deployed revision, and the running
containers (by compose project label) versus the last deployment's services.
States are `synced`, `out_of_sync` (new commit, environment changed or runtime
drift), `stopped` and `not_deployed`.

### Permissions and errors

Every compose route needs `docker:environment:read` plus
`docker:compose:read` (lists, status, files, history), `docker:compose:write`
(applications and environment) or `docker:compose:deploy` (up, pull, down).
Deleting an application needs write and deploy. Directory discovery for the
application form (`GET /docker/compose-apps/repo-dirs?repo_id=&branch=`) also
needs `credentials:git_repo:read`, as does choosing a repository in the form;
viewers without it still see the repository name on applications. A
repository referenced by a live application cannot be deleted (`45001`).
Errors: `44001`–`44099` host metadata, `44100`–`44199` SSH/Engine runtime,
`44204`–`44299` compose execution; Git errors use the Credentials range
(`452xx`). `.env` values are never returned, logged or audited; audits record
key names only.

## Decisions

- **SSH to the host socket** rather than exposing Docker over TCP/TLS: reuses
  SSH credentials and needs nothing new on the host.
- **Optimus fetches Git and pushes files** (rather than hosts pulling Git):
  Git credentials stay central, and every deployment is pinned to a commit.
- **Official `docker compose` on the host** rather than an embedded compose
  library: exact compose semantics with no heavy dependency; hosts need the
  Compose v2 plugin.
- **Never touch unmanaged projects**: creating an application whose project
  name already runs on the host is refused.
- **Out of scope:** automatic sync or webhooks, adopting hand-made projects,
  `build:` services, rollback UI, container logs or exec, image pull/push/build,
  Git submodules and LFS.

See also: [compose checklist](../testing/docker-compose.md).
