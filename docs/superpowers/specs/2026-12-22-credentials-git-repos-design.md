# Git repositories as a shared credential — design

Status: draft for operator review (2026-12-22). Branch
`feature/credentials-git-repos`.

## Intent

Git repositories currently live inside Docker (Containers > Docker > Compose >
Git repositories, table `docker_git_repos`, routes `/docker/git-repos`,
permissions `docker:compose:*`). They are about to be needed by other features
— Helm charts from Git, Kubernetes inventory, Ansible inventory and similar —
so a repository must become a shared configuration owned by Credentials, next
to SSH keys, Kubernetes credentials and cloud keys. Docker Compose GitOps is
the first consumer and is switched to reference it in this change.

The operator decided to treat this as a fresh version, as if Git
repositories had always belonged to Credentials: the schema lineage is
rewritten rather than migrated, and v0.1.6 is withdrawn entirely (release,
tag and images). The next release is v0.1.7.

## Goals

- Credentials > Git repositories: list, create, edit, delete, test connection,
  re-trust host key, with its own `credentials:git_repo:*` permissions.
- One Credentials-owned Git access service that every consumer calls with a
  repository ID and a purpose. It owns credential decryption, SSH host-key
  trust on first use, timeouts and wiping; consumers never see secret
  material.
- Docker Compose applications reference these repositories. Compose behaviour
  (delivery, status, limits, errors other than Git access) is unchanged.
- Documentation, release tooling and project status updated in the same
  change.

## Non-goals

- Any second consumer (Helm, Kubernetes or Ansible inventory). The service is
  shaped for them, but none is built here.
- New Git capabilities: tags, arbitrary refs other than branch plus optional
  commit, submodules, LFS, webhooks, new auth kinds. Auth stays `none`,
  `ssh_key` (SSH key credential) and `token` (HTTPS username plus token).
- Any upgrade path from the schema published in v0.1.6.
- Changing GitHub releases, tags or registries from this branch; removing
  the v0.1.6 Release, tag and images is a separately authorized operator
  action at release time.

## Anti-goals

- A consumer that reads a token or private key itself, or re-implements host
  key pinning. If a future feature needs Git, it goes through the service.
- Losing Compose safety properties (fixed command constructors, compose_root
  rules, never deleting the managed directory recursively).

## Constraints

- AGENTS.md invariants apply, with one explicit operator exception: published
  migration 00022 is rewritten, and v0.1.6 is withdrawn.
- `credentials.Consumer` stays the only way out of the credentials module for
  decrypted material; the Git service is inside the module and returns no
  plaintext.
- Accept only `https` and `ssh` URLs without embedded credentials; TOFU host
  keys with `44106` on mismatch and an explicit Re-trust.
- Module layering `dto.go → repo.go → service.go → handler.go`;
  `cmd/optimus/server.go` stays the only composition root; one shared audit
  recorder; nested `RequirePermission` groups.

## Approaches considered

- **A. Move everything into Credentials and centralise Git access (chosen).**
  New table and package under Credentials; a Credentials-owned Git service
  performs ls-remote and checkout; Docker keeps only compose-specific
  scanning and packing. One place for secret handling and host-key pinning,
  which matters once three or four features use Git.
- B. Move API, permissions and menu only, keep `docker_git_repos`. Cheapest,
  but a shared resource keeps a Docker name and every future consumer imports
  `models.DockerGitRepo`.
- C. Like A, but the Consumer returns decrypted Git auth and each feature
  calls the transport itself. Smaller Credentials surface, but every consumer
  re-implements pinning, wiping and timeouts.

Schema delivery, also decided by the operator: instead of an `ALTER`-based
migration on top of 00022, rewrite the lineage (split 00022 into two files,
below).

## Design

### Schema

Rewrite the tail of the published lineage:

- `00022_create_credentials_git_repos.sql` (replaces
  `00022_create_docker_compose.sql`) creates `credentials_git_repos`:
  `id`, `name` (unique), `description`, `url`, `auth_type`, `ssh_key_id`
  (FK `credentials_ssh_keys`, `ON DELETE RESTRICT`), `username`, `token_enc`,
  `host_key_fingerprint`, `last_checked_at`, `last_check_ok`,
  `last_check_error`, `created_by_user_id`, `created_at`, `updated_at`. No
  `deleted_at`: like every other credential it is hard-deleted. Check
  constraint for the auth shape (`none`: no key, no token; `ssh_key`: key,
  no token; `token`: token, no key); index on `ssh_key_id`.
- `00023_create_docker_compose.sql` carries the rest of the old 00022
  unchanged (the two `docker_hosts` columns, `docker_compose_apps`,
  `docker_compose_deployments`) except:
  `docker_compose_apps.repo_id` references `credentials_git_repos(id)
  ON DELETE RESTRICT` and is nullable, with a check that a live application
  (`deleted_at IS NULL`) has a `repo_id`. This lets a repository be
  hard-deleted after detaching soft-deleted applications, as Credentials does
  for SSH keys. `deployed_repo_id` stays a plain column.
- Schema head becomes 00023, next migration 00024. Business table count
  stays 35 (one table renamed, none added); update `scripts/release/smoke.py`
  (head 23) and its assertion message.

### Backend packages

- `internal/modules/credentials/gitrepo` (moved from `docker/gitrepo`):
  model `models.CredentialGitRepo`, repo, service, handler, DTOs. Same
  request/response shapes as today, minus Compose-specific endpoints.
- Git transport moves from `internal/modules/docker/gitsrc` to a shared
  package (builder picks the exact path, e.g. `internal/infra/gitsrc`):
  `Auth`, `LsRemote`, `Checkout`, `Tree`, `ValidateURL`, host-key callback,
  error mapping. Compose-specific code (`ComposeDirs`, `ComposeFiles`, `Pack`,
  `.env` merge, limits) moves into the Docker module.
- **Git access service** exported by `credentials/gitrepo` for consumers,
  roughly:
  - `Remote(ctx, repoID, purpose) (*Remote, error)` — branches, default
    branch, head SHAs.
  - `Checkout(ctx, repoID, branch, sha, purpose) (*Tree, error)` — shallow
    in-memory checkout at the branch head or the given commit.
  - `Meta(ctx, repoID)` for non-secret metadata (ID, name, URL) when a
    consumer shows or validates a reference.
  Each call loads the repository, builds auth (SSH key through the
  Consumer, token through the shared cipher), records the consumption with
  the purpose (actor from `credentials.WithActor`; system callers use a
  `system:` purpose as today), pins an observed host key while unset, maps a
  mismatch to `44106`, enforces the existing 60-second Git timeout and wipes
  material before returning. The service owns the per-operation lifetime;
  nothing is cached.
- The Credentials module exposes the service (for example
  `credentials.Module.GitRepo`) and an in-use counter hook, mirroring the
  existing nil-safe counters, so Credentials does not import Docker.
- Docker `composeapp` and `deploy` depend on a narrow interface satisfied by
  the Git access service instead of `*gitrepo.Service`; tests keep using
  fakes. Purposes keep their current names (`docker.compose.deploy`, etc.).

### API and permissions

- New permissions in `internal/infra/permissions/codes.go`:
  `credentials:git_repo:read|write|delete|use` (`use` registered, not
  enforced, like the other credential types). Then `make dump-perms` and
  `make perm-check`.
- Routes under `/credentials/git-repos`:
  read — `GET ""`, `GET /:id`, `GET /:id/branches`;
  write — `POST ""`, `PUT /:id`, `POST /probe`, `POST /:id/test`,
  `POST /:id/retrust` (test pins on first use, so it is a write);
  delete — `DELETE /:id`.
- `/docker/git-repos/*` is removed with no alias. Compose directory
  discovery stays in Docker as `GET /docker/compose-apps/repo-dirs?repo_id=&branch=`
  behind `docker:environment:read` + `docker:compose:read` + nested
  `credentials:git_repo:read`.
- Compose application create/update validates the repository through the
  service; choosing a repository in the form needs
  `credentials:git_repo:read`, the same pattern as Docker hosts needing
  `credentials:ssh_key:read` to choose an SSH key.
- Seed: built-in roles follow existing rules (admin and editor get all;
  viewer gets no `credentials:*`). Viewer therefore no longer sees the
  repository list, but still sees the repository name on compose
  applications.
- Swagger: `make swag` and `make swagger-diff`.

### Deletion

Repository deletion follows the Credentials rule: take the row lock (or
advisory lock, as SSH keys do), refuse while live compose applications
reference it, detach `repo_id` on soft-deleted applications, delete the row
and record the audit event in one transaction. The in-use check is
registered by the Docker module through the nil-safe counter hook. SSH-key
deletion keeps refusing while Git repositories reference the key (now
`credentials_git_repos`, no detach needed because repositories are
hard-deleted and the FK is restrictive).

### Errors and audit

- Git errors get their own range, since they are no longer Docker-specific
  (builder's call on exact names): `45001` repository in use, `45002` SSH key in use by Git repositories,
  `45201` Git
  remote unreachable, `45202` Git authentication failed, `45203` branch or
  revision not found. `44106` stays the SSH host-key mismatch code for both
  Docker hosts and Git. `44204`–`44206` stay Docker compose execution codes.
  Message keys move from `docker.git.*`/`docker.git_repo.*` to
  `credentials.git_repo.*`.
- Audit actions `credentials.git_repo.create|update|delete|test|retrust`,
  target type `credentials.git_repo`; tokens are never audited.

### Frontend

- Menu: seed `credentials.git_repos` → `/credentials/git-repos`, component
  `credentials/git-repos/List`, permission `credentials:git_repo:read`,
  after Cloud Keys. Update `web/src/test/fixtures/menu-contract.json`.
- Move `GitRepos.vue`/`GitRepoForm.vue` and their tests to
  `web/src/views/credentials/git-repos/` following the existing credential
  list layout; API module `web/src/api/credentials/git-repo.ts`, provided in
  `main.ts`; actions gated by `v-permission` with the new codes.
- Compose page loses the Apps/Git repositories switch and shows applications
  only. `AppForm.vue` keeps the repository picker (new API) and adds a
  "Manage Git repositories" link to `/credentials/git-repos`, like the SSH-key
  link in the repository form.
- i18n keys move to `credentials.git_repo.*` with zh-CN/en-US parity; error
  code mappings updated.

### Documentation

In the same change:

- `docs/architecture/credentials.md`: Git repositories as a credential type
  (table, auth kinds, write-only token, TOFU, Git access service, deletion,
  hard delete, permissions, error range, purpose strings).
- `docs/architecture/docker.md`: Compose references Credentials repositories;
  remove repository data/permissions; keep compose delivery.
- `docs/operations/docker.md`, `docs/testing/docker-compose.md`: new menu
  location, permissions and order of operations.
- AGENTS.md Status and invariants (schema head 00023, next 00024; latest
  release v0.1.5, next v0.1.7; Git invariants under Credentials),
  `docs/history.md` (migration table, v0.1.6 withdrawal of Release, tag and
  images as an operator exception, 00022 rewrite), `CHANGELOG.md`,
  `docs/operations/recovery.md`, `docs/releases/INSTALL.md`,
  `docs/installation.md` and `docs/installation_zh.md` (`VERSION=v0.1.5`
  until v0.1.7 ships).
- `docs/releases/v0.1.6.md` and `docs/releases/records/v0.1.6.md` are
  removed, following the precedent for v0.1.0–v0.1.4 (history keeps the
  row, marked withdrawn, images deleted; v0.1.6 is never reused).
- Delete this spec and its plan after merge, as `docs/superpowers/README.md`
  requires.

## Testing

- Migration tests: fresh up to 00023, down/up, table count, FK and check
  constraints.
- Service tests for the Git access service: purposes and actor recorded,
  material wiped, host key pinned while unset and `44106` on mismatch,
  timeouts.
- Deletion tests: refused by live application, detaches deleted
  applications, SSH-key deletion refused by a repository.
- Handler/route tests for permission gating, including compose `repo-dirs`.
- Existing compose, deploy and integration tests (`tests/integration`) moved
  to the new seams and still green; `make test`, `make test-int`,
  `make lint`, `make perm-check`, `make swagger-diff`, `bun run lint`,
  `typecheck`, `i18n:check`, `test`.
- Manual: the compose checklist end to end on Colima with a real Git remote
  (HTTPS token and SSH key).

## Calls made by the designer (check these)

- Hard delete for repositories, with a nullable `repo_id` on compose
  applications guarded by a live-row check.
- New `45xxx` Git error range; `44106` kept for host-key mismatch.
- `/docker/git-repos` removed without alias.
- `repo-dirs` stays a Docker endpoint, gated additionally by
  `credentials:git_repo:read`.
- The Git service lives inside the credentials module and returns no
  plaintext; the Consumer interface gains nothing.
- Built-in viewer role loses repository list access (consistent with all
  `credentials:*`).

## Left to the builder

Exact package paths and type names, interface method signatures, lock style
(row lock vs advisory lock), how error constants are named, file split of
the frontend components, test file organisation.
