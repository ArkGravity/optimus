# Docker Compose GitOps

Containers → Docker manages SSH-tunnelled Docker hosts with live image and
container operations ([2026-11-18 design](2026-11-18-docker-management-design.md)).
That design left compose and image pull out of scope; this design deliberately
reopens them.

## Intent

The operator wants an ArgoCD-style GitOps flow for docker compose. One Git
repository is the single source of truth for compose files. After a commit
changes a compose file, the change is released to the bound host or hosts,
manually now and automatically later.

- **Phase 1 (this design):** register Git repositories, define Compose
  Applications, show Git content and sync status, and run manual pull, up and
  down.
- **Phase 2 (later, not designed here):** automatic up when Git changes. Phase 1
  data and status computation must make this a worker addition, not a remodel.

## Goals

- Git is the only source of compose files. Every deployment is pinned to an
  exact commit SHA.
- A Compose Application is repository + branch + directory path + target host +
  compose project name. The same directory may be deployed to several hosts as
  separate applications; the repository holds no host information.
- Each application shows the Git HEAD commit, the last deployed commit, sync
  status, services and containers, the compose file and deployment history.
- Manual operations: refresh Git, pull, up and down. Each is recorded as a
  deployment and audited.
- Secrets live in the Optimus vault as per-application environment variables and
  are written to the host as `.env` (mode 0600) at deploy time.

## Non-goals (phase 1)

- Automatic sync, webhooks and background polling.
- Adopting or listing hand-deployed compose projects. Creating an application
  whose project name already exists on that host (any container labelled
  `com.docker.compose.project=<name>`) is refused; the operator migrates such
  projects by hand.
- Services with `build:`. Any such service rejects the deployment with a clear
  message; CI builds images and Git changes tags.
- Rollback UI, container logs, exec, deleting bind-mounted host data, Git
  submodules and LFS.

## Anti-goals

- No arbitrary remote shell. Remote execution is a fixed allow-list of commands
  built only from validated tokens.
- Git credentials and secrets never leave Optimus, except the rendered `.env` on
  the target host. They are never returned by APIs, logged, or included in
  deployment output.
- Hosts need neither Git credentials nor a git binary.
- Optimus never touches compose projects it did not create.

## Approaches

- **A. Optimus fetches Git, pushes files over SSH and runs allow-listed
  `docker compose` commands over SSH (chosen by the operator).** Keeps official
  compose semantics, centralizes credentials and pins deployments to commits.
  Costs: hosts need the compose v2 plugin, and a new SSH exec and file-write
  capability must be tightly constrained.
- B. Embed the compose Go library and drive the Engine through the existing
  tunnel. Hosts need no plugin, but the dependency tree is very heavy, with high
  conflict risk against Go 1.25 and `docker/docker v28`. Rejected.
- C. Hosts run `git pull` themselves. Simplest, but spreads Git credentials to
  hosts and lets host directories drift from Git. Rejected.

## Operator decisions

- Repository layout: one directory per project (for example
  `apps/nginx/compose.yaml`); host binding lives in Optimus.
- Secrets: encrypted per-application variables in the vault, written to `.env`
  (0600) on deploy.
- Hand-deployed projects are ignored; a same-name project on the host refuses
  creation.
- `build:` is unsupported in phase 1.
- Implementation approach A.
- `down` offers an optional "remove volumes" choice (`docker compose down -v`).

## Data

Additive migration `00022_create_docker_compose.sql`:

- `docker_git_repos`: id, name (unique among live rows), description, url,
  auth_type (`none`|`ssh_key`|`token`), ssh_key_id (FK `credentials_ssh_keys`,
  RESTRICT), username, token_enc (vault bytes), host_key_fingerprint (nullable,
  SSH only), last_checked_at, last_check_ok, last_check_error,
  created_by_user_id, timestamps, deleted_at. A check constraint shapes auth the
  way `docker_hosts` does. SSH key deletion refuses live repository references,
  extending the existing in-use pattern used by Docker hosts.
- `docker_compose_apps`: id, name (unique among live rows), description,
  repo_id (FK RESTRICT), branch, path (repository-relative directory), host_id
  (FK `docker_hosts`, RESTRICT), project_name (compose rule
  `^[a-z0-9][a-z0-9_-]*$`, unique among live rows per host), env_enc
  (vault-encrypted JSON map), env_keys (plaintext names for display),
  env_revision (bumped on every env change), last_deployed_sha,
  last_deployed_env_revision, last_deploy_status, runtime_state
  (`not_deployed`|`deployed`|`stopped`), ever_deployed, created_by_user_id,
  timestamps, deleted_at.
- `docker_compose_deployments`: id, app_id, action (`up`|`pull`|`down`),
  commit_sha, remove_volumes, status (`pending`|`running`|`succeeded`|`failed`),
  services (jsonb: service → image from the resolved config), volumes (jsonb:
  named non-external volumes from the resolved config), manifest (jsonb: files
  Optimus placed), output (capped and redacted text), error (safe text),
  actor_user_id, created_at, started_at, finished_at. A partial unique index on
  `(app_id) WHERE status IN ('pending','running')` allows one active deployment
  per application.
- `docker_hosts` gains `host_key_fingerprint` (nullable).
- Deleting a live Docker host or Git repository is refused while live
  applications reference it.

## Git access

- Server-side Git client: go-git `v5.19.2`, the newest release whose go.mod
  declares Go 1.25 (v5.19.3+ requires Go 1.26). The `client-go` and Helm pins
  must hold after `go mod tidy`.
- No cache. Each operation uses `ls-remote` to resolve the branch HEAD, then
  checks out the commit in memory (go-git memory storage and an in-memory
  filesystem), so nothing is written to disk.
- Authentication: SSH keys only through `credentials.Consumer.GetSSHKey` with a
  purpose such as `docker.compose.git.<op>`; HTTPS tokens through the shared vault
  cipher (the same pattern as Helm repository passwords and Docker host
  passwords). Wipe material after use. Generic Git only, with no GitHub or GitLab
  APIs.
- SSH host keys of Git servers use trust on first use: the fingerprint is pinned
  on the first successful test or save; a mismatch is refused with a safe error;
  a `docker:compose:write` user may explicitly re-trust. HTTPS uses system CA
  roots.
- Packing the application directory rejects paths that escape the repository,
  symlinks, oversized files and oversized totals (the builder picks limits, for
  example 10 MiB total).

## Remote execution and delivery

- Extend `internal/modules/docker/client` with an SSH session that runs one
  allow-listed command with stdin, bounded output and a timeout, reusing the
  existing dial and auth-material path (`host.Service` material and `Dial`).
- Managed directory: `<compose_root>/<project_name>/`. compose_root is a
  per-host column (see the 2026-12-15 addendum); it must be a validated
  absolute path.
- Allow-listed commands. All tokens are validated, then shell-quoted, and
  `DOCKER_HOST=unix://<socket_path>` comes from the host row:
  - `docker compose version` (preflight)
  - upload: `tar -x` from stdin into a staging directory, then replace manifest
    files in the managed directory; `.env` is written with mode 0600
  - `docker compose -p <p> --project-directory <dir> config --format json` as the
    authoritative validation: reject `build`, capture service images and named
    volumes
  - `... pull`, `... up -d --remove-orphans`, `... down`, and `... down -v` only
    when `remove_volumes` is explicitly requested
  - removal of manifest files and `.env` (never recursive)
- Runtime data is never destroyed by file delivery. Relative bind mounts such as
  `./data:/var/lib/mysql` keep data inside the managed directory, so:
  - each deployment records the manifest of Git files it placed; the next
    deployment replaces or removes only manifest files and `.env`, leaving other
    files untouched;
  - application deletion removes only manifest files and `.env` and never deletes
    the directory recursively, even with `remove_volumes`; leftover content is
    reported in the delete result.
- Deploy flow: resolve SHA → fetch → pack → upload to staging → validate with
  `config` → replace manifest files → `pull` → `up -d`. A failure before
  replacement leaves the running project untouched.
- If the repository directory contains its own `.env`, it is merged with the
  vault variables, and vault keys win. `.env` follows standard compose semantics:
  it drives `${VAR}` interpolation. Authors who want values inside containers use
  `env_file: .env` or `${VAR}` in `environment:`.
- Execution is asynchronous, like manual assets sync. The handler creates a
  `pending` deployment and returns its ID. A worker claims it with a conditional
  `UPDATE ... SET status='running' WHERE status='pending'`, so no long
  transaction-scoped lock is held. Optimus runs as a single instance; on startup,
  stale `running` rows are marked `failed` (interrupted). The frontend polls the
  deployment. The overall timeout and per-step limits are bounded (the builder
  picks them, for example 10 minutes overall).
- stdout and stderr are captured, capped, and redacted of env values and
  credentials.

## Actions

- **up** (shown as "Deploy") syncs to a target SHA: branch HEAD by default, or
  the currently deployed SHA to apply env-only changes. On success it sets
  `last_deployed_sha`, `last_deployed_env_revision`, the recorded services and
  volumes, and `runtime_state = deployed`.
- **pull** refreshes images for the already deployed files (`docker compose pull`
  in the managed directory). No upload; the SHA is unchanged; useful for mutable
  tags. It requires a prior successful deploy.
- **down** runs in the managed directory with the deployed files. The SHA is kept
  and `runtime_state` becomes `stopped`; the next up restarts it.
  - Optional `remove_volumes` adds `-v`; it is off by default. The confirmation
    states that named volumes declared in the compose file and anonymous volumes
    are removed, while `external: true` volumes and bind-mounted host directories
    are not, and lists the named volumes from the last successful deployment.
    Checking it requires typing the project name. It is recorded on the
    deployment and audited as a distinct event.
- **Delete application** requires `docker:compose:write` and
  `docker:compose:deploy`. By default it runs down (with the same optional
  `remove_volumes`), then removes manifest files and `.env`. If the host is
  unreachable, deletion fails unless the user chooses "remove from Optimus only
  (leave running)", which is audited.
- `host_id` and `project_name` are immutable once an application has ever been
  deployed (delete and recreate instead). `repo_id`, `branch`, `path` and
  environment variables are editable and surface as OutOfSync.

## Status

Live status is computed on demand, with no background polling:

- Git: branch HEAD SHA (`ls-remote`) compared with `last_deployed_sha`.
- Configuration: `env_revision` compared with `last_deployed_env_revision`.
- Runtime (Engine API through the existing tunnel): containers labelled with the
  project, compared with the last successful deployment's services and images,
  with running counts.
- Values: `Synced`, `OutOfSync` (reasons: new commit, env changed, runtime
  drift), `Stopped`, `NotDeployed`, `Unknown` (host or Git unreachable), plus the
  last deployment result.
- The applications list shows stored values (last result and deployed SHA) and
  offers a per-row "check" for live status; the detail page computes live status.
  The list never fans out live calls on load.

## Permissions

Add in `internal/infra/permissions/codes.go`, then run `make dump-perms` and
`make perm-check`:

- `docker:compose:read`: view repositories, applications, status, compose files
  and deployments.
- `docker:compose:write`: manage repositories, applications and environment
  variables.
- `docker:compose:deploy`: up, pull and down (the ArgoCD "sync" equivalent).

These are additive to `docker:environment:read`, which still gates the Docker
menu and route; the Services view also reuses Docker container reads. Seed grants
admin and editor all three and viewer read. Custom roles need explicit grants.
No menu-contract change is expected.

## API

Under `/api/v1/docker`, using the fixed envelope; regenerate Swagger:

- `GET/POST /git-repos`, `GET/PUT/DELETE /git-repos/:id`,
  `POST /git-repos/:id/test`, `POST /git-repos/probe`,
  `POST /git-repos/:id/retrust`, `GET /git-repos/:id/branches`,
  `GET /git-repos/:id/compose-dirs?branch=` (directories at HEAD containing
  `compose.yaml`, `compose.yml`, `docker-compose.yaml` or `docker-compose.yml`)
- `GET/POST /compose-apps`, `GET/PUT/DELETE /compose-apps/:id`
- `GET /compose-apps/:id/status`,
  `GET /compose-apps/:id/files?ref=<sha|head>` (read-only compose file text from
  Git)
- `PUT /compose-apps/:id/env` (write-only values; responses return keys only)
- `POST /compose-apps/:id/deployments`
  `{action: up|pull|down, commit_sha?, remove_volumes?}` returns the deployment ID
- `GET /compose-apps/:id/deployments`, `GET /compose-apps/:id/deployments/:depId`
- `POST /hosts/:id/retrust` for Docker host key re-trust
  (`docker:environment:write`)

All mutations are audited through the shared recorder; env changes record key
names only.

## UI

Containers → Docker:

- A new `Compose` header section in `dockerSections`
  (`web/src/views/containers/sections.ts`), gated by `docker:compose:read`, with
  an Applications | Git Repositories resource switch above the toolbar. Existing
  conventions apply: no card title, and create actions in the filter row.
- Git Repositories: the "Add repository" form drawer mirrors `HostForm.vue`.
  - Fields: name, description, URL and auth type (None, SSH key or HTTPS token).
    Auth type is preselected from the URL scheme (`git@host:org/repo.git` or
    `ssh://` → SSH key; `https://` → None, switchable to Token); a mismatched
    scheme and auth type is a validation error.
  - SSH key: an `a-select` over existing Credentials → SSH Keys through the
    injected `sshKeyApi.list` (as HostForm does), plus a refresh button and a
    link that opens Credentials → SSH Keys in a new tab to create one. There is
    no username field: the SSH user comes from the URL, and the hint says the
    key's stored username is ignored and that the public key must be added to the
    Git server as a read-only deploy key.
  - HTTPS token: optional username and a write-only token (empty on edit keeps
    the stored token).
  - "Test connection" runs `ls-remote` and shows the branch count, the default
    branch and, for SSH, the server fingerprint to be pinned. Save probes first
    and fails closed.
- Applications list: name, repo@branch:path, host, project, stored status, short
  deployed SHA, last result, and actions (Deploy, Pull, Down) under
  `v-permission`.
- Application form: repository select, branch select from `ls-remote`, path
  picker from `compose-dirs`, host select, project name.
- Application detail route `/containers/docker/compose/:id` with tabs:
  Overview (HEAD versus deployed SHA, status reasons), Services (project
  containers, reusing the container detail drawer), Compose file (read-only,
  deployed versus HEAD toggle), Environment (keys; write-only value editing) and
  Deployments (history and output, polled while running).
- Keep zh-CN and en-US locale parity.

## Security

- Docker host key pinning: the current dialer uses `InsecureIgnoreHostKey`.
  Because hosts now receive files and commands, all Docker host connections use
  trust on first use: record the fingerprint on the first successful connection,
  refuse a mismatch with a safe error, and allow an explicit re-trust by a
  `docker:environment:write` user. Existing hosts pin on their next successful
  connection.
- The SSH user must be able to write compose_root and use the Docker socket;
  document this in `docs/operations/docker.md`, together with `.env` semantics,
  bind-mount behaviour and the compose plugin prerequisite.
- Client errors never contain raw SSH, Git or compose payloads (`apperr` only),
  and outputs are redacted.

## Addendum (2026-12-15): per-host compose directory

The first production deploy failed because the SSH user could not create the
fixed `/opt/optimus/compose`. Operator decisions:

- `docker_hosts.compose_root` (nullable, absolute, quoting-safe; part of
  migration 00022). Its default is
  `<SSH user home>/optimus-compose`, where home is the real `$HOME` read over
  SSH, never assumed to be `/home/<user>`; the stored value is a concrete path.
- Host probe and test check compose readiness over a second SSH connection
  that must present the host key the Engine connection observed: resolve the
  root, `mkdir -p` it and `test -w` it (`compose.HomeDir`, `compose.PrepareRoot`),
  then `docker compose version`. A failed compose check is reported next to a
  successful Engine check and never fails the host test. A test of a host
  without a root pins the derived root when the checks pass (TOFU-like,
  audited).
- The root is immutable while any live application on the host has been
  delivered or has a pending or running deployment (host row lock). The first
  delivery is recorded only if the host still has the root the deployment
  used.
- Deploying to a host without a root is refused before any command is sent;
  an upload failure caused by permissions reports the directory instead of a
  generic failure.

This per-host directory is the operating standard; the fixed
`/opt/optimus/compose` in the original design and plan is superseded. Delivered
in PR #23 (`9cdd90f`) and accepted in Production at `main-9cdd90f`
(2026-12-15).

## Left to the builder

Git library confirmation; size and time limits; tar or SFTP for upload (tar
through the allow-listed stdin is preferred because it needs no new dependency);
package layout inside `internal/modules/docker` (for example `gitrepo/` and
`compose/`); UI polling cadence.

## Verification

- Migration 00022 up, down and up again under dockertest (`make test-int`).
- Unit tests: command builder (allow-list, quoting, bad-token rejection), packer
  (symlinks, escapes, size), redaction, status computation, the deployment state
  machine and the one-active-deployment rule. The existing fake SSH server
  (`startFakeSSH`) is extended with exec and stdin.
- Git tests against a local bare repository, with no network access.
- `make lint`, `make test`, `make swag && make swagger-diff`,
  `make dump-perms && make perm-check`, and from `web/`: `bun run lint`,
  `bun run typecheck`, `bun run i18n:check`, `bun run test`.
- Local Colima smoke: an SSH-enabled Docker host container with the compose
  plugin; deploy a sample repository application, change an image tag in Git,
  observe OutOfSync → Deploy → Synced, then Down with and without remove volumes.
- No commit, push, PR, release or deployment without explicit operator
  authorization for that specific change.
