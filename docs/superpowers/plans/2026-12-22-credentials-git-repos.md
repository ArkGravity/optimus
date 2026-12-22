# Git Repositories as a Shared Credential — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Move Git repositories from Docker into Credentials as a shared,
hard-deleted credential type with its own permissions and a Credentials-owned
Git access service; Docker Compose GitOps becomes its first consumer.

**Architecture:** Rewrite the migration tail (00022 = `credentials_git_repos`,
00023 = Docker Compose). Generic Git transport moves to `internal/infra/gitsrc`;
compose-only scanning/packing moves into Docker. `credentials/gitrepo` owns CRUD,
probe/test/retrust/branches and the consumer API (`Meta`, `Remote`, `Checkout`),
which decrypts, pins host keys, audits consumption and wipes material. Docker
depends on a narrow `GitSource` interface and registers an in-use counter.

**Tech Stack:** Go 1.25, Gin, GORM, goose, go-git; Vue 3 + Ant Design Vue,
Vitest, Bun.

**Spec:** `docs/superpowers/specs/2026-12-22-credentials-git-repos-design.md`

## Global Constraints

- Operator exception: rewrite published 00022; v0.1.6 is withdrawn (Release,
  tag and images); next release is v0.1.7; no upgrade path from v0.1.6.
- Schema head becomes 00023, next 00024; business table count stays 35.
- `go.mod` stays `go 1.25`; no new modules (go-git is already a dependency).
- URLs: only `https` and `ssh`, no embedded credentials. Auth kinds: `none`,
  `ssh_key`, `token`. Tokens write-only, never returned, logged or audited.
- TOFU: pin while unset, mismatch → `44106`, cleared only by Re-trust.
- Git operation timeout 60 s (unchanged); compose limits unchanged
  (500 files, 2 MiB each, 10 MiB total).
- Permissions: `credentials:git_repo:read|write|delete|use` (`use` not
  enforced). Add only in `internal/infra/permissions/codes.go`, then
  `make dump-perms` and `make perm-check`.
- Errors: `45001` repository in use (409), `45002` SSH key in use by Git
  repositories (409), `45201` Git unreachable (500), `45202` Git auth failed
  (500), `45203` branch or revision not found (404). `44106` unchanged.
  Message keys `credentials.git_repo.*`.
- Audit: `credentials.git_repo.create|update|delete|test|retrust`, consumption
  `credentials.consume`, target type `credentials.git_repo`.
- `/docker/git-repos` removed, no alias. API changes: `make swag` +
  `make swagger-diff`.
- Code comments in English; zh-CN/en-US parity; Bun only for web.
- Go caches under `tmp/` via the Makefile; tests on Colima Docker;
  `GOTOOLCHAIN=go1.25.0 make lint` if local Go is newer.
- Do not commit without operator authorization; each "Commit" step below
  runs only once the operator has authorized commits for this branch.

## Review Focus

1. Deleting a repository used by a live compose app → `45001`, nothing
   deleted; used only by soft-deleted apps → those apps' `repo_id` becomes
   NULL and the repository is gone (Task 4 tests).
2. SSH host key changes on the Git server → `44106` from every path (test,
   branches, compose status, deploy checkout), and the stored fingerprint is
   not overwritten (Task 5 tests).
3. A user with `docker:compose:write` but no `credentials:git_repo:read`
   opens the compose form → repository list 403s; the form shows the error
   instead of an empty, silently broken picker (Task 9 test).
4. Probe while editing a token repository with an empty token and a changed
   URL → stored token is not sent to the new URL (Task 5 test, carried over).
5. Compose application listing after its repository's soft-deleted apps were
   detached → live listing unaffected; nothing scans a NULL `repo_id` into
   `uint64` (Task 4 test).

---

### Task 1: Rewrite migrations and models

**Files:**
- Delete: `migrations/00022_create_docker_compose.sql`
- Create: `migrations/00022_create_credentials_git_repos.sql`
- Create: `migrations/00023_create_docker_compose.sql`
- Create: `internal/models/credential_git_repo.go`
- Modify: `internal/models/docker_compose.go` (remove `DockerGitRepo`; `Repo *CredentialGitRepo`)
- Modify: `cmd/optimus/migrate_test.go:44`, `cmd/optimus/migrate_multicloud_acceptance_test.go:184-185`
- Move+modify: `internal/modules/docker/compose_migration_test.go` (keep docker-side assertions)
- Create: `internal/modules/credentials/gitrepo/migration_test.go` (`dbtest` tag, like other migration tests)
- Modify: `scripts/release/smoke.py:207-208` (Goose head `"23"`, message "Goose head 23")

**Interfaces:**
- Produces: table `credentials_git_repos` (columns per spec, no `deleted_at`);
  `models.CredentialGitRepo` with `TableName() = "credentials_git_repos"` and
  the same Go fields as the old `DockerGitRepo` minus `DeletedAt`;
  `docker_compose_apps.repo_id` nullable. Go field `DockerComposeApp.RepoID`
  stays `uint64` (live rows are never NULL; no code loads soft-deleted apps).

- [ ] **Step 1: Write failing migration tests**

`TestMigration_CredentialGitRepos`: after `up`, table `credentials_git_repos`
exists and `docker_git_repos` does not; insert with `auth_type='token'` and
NULL `token_enc` fails the check constraint; duplicate `name` fails; deleting
an SSH key referenced by a repository fails (RESTRICT).
`TestMigration_DockerCompose` (updated): live app with NULL `repo_id` fails
`docker_compose_apps_live_repo` check; soft-deleted app with NULL `repo_id`
is accepted; deleting a repository referenced by any app fails (RESTRICT).
`TestRunGoose_UpAppliesAllMigrations`: table list contains
`credentials_git_repos`, not `docker_git_repos`; max version 23.

- [ ] **Step 2: Run to verify failure**

Run: `go test -tags dbtest ./cmd/optimus/... ./internal/modules/docker/ ./internal/modules/credentials/gitrepo/ -run 'Migration|RunGoose' -race -count=1`
Expected: FAIL (table missing / version 22).

- [ ] **Step 3: Write migrations and model**

00022: old `docker_git_repos` definition renamed to `credentials_git_repos`,
`deleted_at` removed, constraint `credentials_git_repos_auth_shape` (without
the `deleted_at IS NOT NULL OR` escape), plain unique index
`credentials_git_repos_name_unique` on `name`, index
`credentials_git_repos_ssh_key_id_idx` on `ssh_key_id WHERE ssh_key_id IS NOT NULL`.
00023: remainder of old 00022 verbatim, except `repo_id BIGINT REFERENCES
credentials_git_repos(id) ON DELETE RESTRICT` (nullable) plus
`CONSTRAINT docker_compose_apps_live_repo CHECK (deleted_at IS NOT NULL OR repo_id IS NOT NULL)`.
Each file has its own `-- +goose Down`.

- [ ] **Step 4: Run tests to verify pass** (same command) — Expected: PASS.

- [ ] **Step 5: Commit** — `feat(migrations): move Git repositories to credentials_git_repos`

---

### Task 2: Shared Git transport and compose file helpers

**Files:**
- Move: `internal/modules/docker/gitsrc/{auth.go,remote.go}` → `internal/infra/gitsrc/`
- Move: `internal/modules/docker/gitsrc/{scan.go,pack.go}` → `internal/modules/docker/composefs/`
- Split: `internal/modules/docker/gitsrc/gitsrc_test.go` into `internal/infra/gitsrc/gitsrc_test.go` and `internal/modules/docker/composefs/composefs_test.go`
- Modify: `internal/infra/errors/codes.go`, `errors.go`, `codes_test.go`

**Interfaces:**
- Produces (package `gitsrc`, unchanged signatures): `Auth{Kind, Username,
  Token, PrivateKey, Passphrase, PinnedHostKey}`, `(*Auth).Wipe()`,
  `LsRemote(ctx, url string, a Auth) (*Remote, map[string]string, error)`,
  `Checkout(ctx, url, branch, sha string, a Auth) (*Tree, error)`,
  `ValidateURL(raw string) (string, error)`, consts `AuthNone`, `AuthSSHKey`,
  `AuthToken`.
- Produces (package `composefs`): `ComposeDirs(fs billy.Filesystem, limit int) ([]string, error)`,
  `ComposeFiles(fs, dir) ([]File, error)`, `Pack(fs, mtime, dir, env) ([]byte, []string, error)`.
- Produces (apperr): `CodeGitRepoInUse=45001`, `CodeGitRepoSSHKeyInUse=45002`,
  `CodeGitUnreachable=45201`, `CodeGitAuthFailed=45202`,
  `CodeGitRefNotFound=45203`; remove `CodeDockerGitUnreachable`,
  `CodeDockerGitAuthFailed`, `CodeDockerGitRefNotFound`. HTTP status per
  Global Constraints.

- [ ] **Step 1: Update `codes_test.go`** with the five new codes, their
  values and statuses, and a range check `45000 ≤ code < 46000`; run
  `go test ./internal/infra/errors/ -race -count=1` → FAIL (undefined).
- [ ] **Step 2: Add codes and status mapping**; rerun → PASS.
- [ ] **Step 3: Move files** with `git mv`; `gitsrc` errors use the new codes
  and keys `credentials.git_repo.unreachable|auth_failed|ref_not_found|url_unsupported|host_key_mismatch`
  (`host_key_mismatch` keeps `CodeDockerHostKeyMismatch`). Update all imports.
- [ ] **Step 4: Run** `go build ./... && go test ./internal/infra/gitsrc/ ./internal/modules/docker/composefs/ -race -count=1` → PASS (moved tests updated for new codes).
- [ ] **Step 5: Commit** — `refactor: share Git transport and split compose file helpers`

---

### Task 3: Permissions and seed menu

**Files:**
- Modify: `internal/infra/permissions/codes.go` (after `cloud_key` block)
- Modify: `internal/seed/seed.go:202-206`
- Modify: `web/src/test/fixtures/menu-contract.json`
- Regenerate: `docs/` permission catalog via `make dump-perms`
- Test: existing seed/permission tests

**Interfaces:**
- Produces: codes `credentials:git_repo:read|write|delete|use`
  (names `perm.credentials.git_repo.*`, category `credentials`); menu
  `{Code: "credentials.git_repos", Name: "menu.credentials.git_repos",
  Path: "/credentials/git-repos", Component: "credentials/git-repos/List",
  PermissionCode: "credentials:git_repo:read"}` after Cloud Keys.

- [ ] **Step 1: Extend seed test**: menu `credentials.git_repos` exists under
  `credentials`; editor has `credentials:git_repo:write`; viewer has no
  `credentials:git_repo:read`. Run the seed tests → FAIL.
- [ ] **Step 2: Add codes and menu**; `make dump-perms && make perm-check`; update `menu-contract.json`.
- [ ] **Step 3: Run** seed tests and `cd web && bun x vitest run src/test` (menu contract) → PASS.
- [ ] **Step 4: Commit** — `feat(credentials): register Git repository permissions and menu`

---

### Task 4: `credentials/gitrepo` repository, CRUD and deletion

**Files:**
- Move: `internal/modules/docker/gitrepo/{dto.go,repo.go,service.go,url_test.go,jsonhelper_test.go,service_test.go}` → `internal/modules/credentials/gitrepo/`
- Modify: `internal/modules/credentials/sshkey/{service.go,repo.go,deletion_test.go}`
- Modify: `internal/modules/docker/host/inuse/inuse.go` (remove Git functions)

**Interfaces:**
- Consumes: `models.CredentialGitRepo` (Task 1), apperr codes (Task 2).
- Produces:
  ```go
  type InUseCounter interface {
      CountLiveByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) (int64, error)
      DetachDeletedByRepoID(ctx context.Context, tx *gorm.DB, repoID uint64) error
  }
  type SSHKeyConsumer interface {
      Consume(ctx context.Context, actor *uint64, id uint64, purpose string) (*sshkey.ConsumeRecord, error)
  }
  func NewService(repo *Repo, cipher Cipher, keys SSHKeyConsumer, rec *audit.Recorder) *Service
  func (s *Service) SetInUseCounter(c InUseCounter) // nil-safe: nil means no references
  func (s *Service) List/Get/Create/Update/Delete(...) // signatures as today
  ```
  `Cipher` is a local `interface{ Seal([]byte) ([]byte, error); Open([]byte) ([]byte, error) }`
  (no import of docker/host). `Repo.DeleteTx(ctx, tx, id)` hard-deletes;
  `Repo.CountLiveApps`/`SoftDeleteTx` are removed. `sshkey.Repo` gains
  `CountGitReposBySSHKeyID(ctx, tx, id) (int64, error)` over
  `models.CredentialGitRepo`.

- [ ] **Step 1: Write failing tests** (`dbtest`):
  `TestDelete_RefusedByLiveApp` — counter returns 2 → `45001`, key
  `credentials.git_repo.in_use`, row still present.
  `TestDelete_DetachesThenDeletes` — counter returns 0 → `DetachDeletedByRepoID`
  called inside the same tx, row gone, one `credentials.git_repo.delete`
  audit row with `name`.
  `TestDelete_NilCounter` — deletes.
  `TestSSHKeyDelete_RefusedByGitRepo` (in `sshkey/deletion_test.go`) →
  `45002`, key `credentials.ssh_key.in_use_by_git_repos`.
  Existing CRUD tests: audit actions renamed to `credentials.git_repo.*`.
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/credentials/... -race -count=1` → FAIL.
- [ ] **Step 3: Implement** the move, hard delete inside `repo.Transaction`
  with `GetForUpdate` (row lock), counter calls, delete, audit via
  `audit.WithTx(tx)`. Strip `Branches`/`ComposeDirs`/`Auth`/`PinObserved`
  from this task's scope (Task 5 owns Git calls).
- [ ] **Step 4: Run** same command → PASS.
- [ ] **Step 5: Commit** — `feat(credentials): Git repository CRUD with hard delete`

---

### Task 5: Git access service (probe, test, retrust, branches, consumer API)

**Files:**
- Modify: `internal/modules/credentials/gitrepo/service.go`
- Create: `internal/modules/credentials/gitrepo/access.go`
- Test: `internal/modules/credentials/gitrepo/access_test.go`, carried-over probe/test tests

**Interfaces:**
- Consumes: `gitsrc` (Task 2), `SSHKeyConsumer` (Task 4).
- Produces:
  ```go
  type Meta struct { ID uint64; Name, URL string }
  type (
      LsRemoteFunc func(ctx context.Context, url string, a gitsrc.Auth) (*gitsrc.Remote, map[string]string, error)
      CheckoutFunc func(ctx context.Context, url, branch, sha string, a gitsrc.Auth) (*gitsrc.Tree, error)
  )
  func (s *Service) SetGit(ls LsRemoteFunc, co CheckoutFunc) // tests only
  func (s *Service) Meta(ctx context.Context, id uint64) (*Meta, error)
  func (s *Service) Remote(ctx context.Context, actorID, id uint64, purpose string) (*gitsrc.Remote, map[string]string, error)
  func (s *Service) Checkout(ctx context.Context, actorID, id uint64, branch, sha, purpose string) (*gitsrc.Tree, error)
  func (s *Service) Probe / Test / Retrust / Branches(...) // as today
  ```
  `actorID == 0` means a system caller: the purpose is prefixed `system:`.
  `Remote`/`Checkout` load the row, build auth (SSH key via
  `SSHKeyConsumer.Consume`, token via `Cipher.Open`), record one
  `credentials.consume` audit (target `credentials.git_repo`, payload
  `name`, `purpose`) when auth is not `none`, call the transport, pin an
  observed fingerprint while unset, and `defer a.Wipe()`. Not-found →
  `CodeNotFound`, key `credentials.git_repo.not_found`.

- [ ] **Step 1: Write failing tests**:
  `TestRemote_TokenAuditedAndWiped` — fake `ls` captures `Auth`; after return
  the captured token slice is all zero; one consume audit with
  `purpose="docker.compose.app.status"`.
  `TestRemote_SystemPurpose` — `actorID=0` → `SSHKeyConsumer` receives
  `actor=nil`, purpose `system:docker.compose.deploy`.
  `TestCheckout_PinsWhenUnset` — tree fingerprint `SHA256:a` → stored.
  `TestCheckout_KeepsPinnedOnMismatch` — fake returns `44106` → error
  `44106`, stored fingerprint unchanged.
  `TestProbe_StoredTokenNotSentToNewURL` (carried over, still passing).
  `TestRemote_NoneAuthNoAudit`.
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/credentials/gitrepo/ -race -count=1` → FAIL.
- [ ] **Step 3: Implement** in `access.go`; `Test`/`Branches` reuse `Remote`.
- [ ] **Step 4: Run** → PASS.
- [ ] **Step 5: Commit** — `feat(credentials): Git access service for consumers`

---

### Task 6: Handler, routes and module wiring

**Files:**
- Move+modify: `internal/modules/docker/gitrepo/handler.go` → `internal/modules/credentials/gitrepo/handler.go`
- Modify: `internal/modules/credentials/module.go`, `internal/modules/credentials/module_test.go`
- Modify: `cmd/optimus/server.go` (~200-262)
- Regenerate: `api/docs/*`, `docs/api/swagger.json`

**Interfaces:**
- Produces: `credentials.Module.GitRepo *gitrepo.Service`; routes under
  `/credentials/git-repos`: read `GET ""`, `GET /:id`, `GET /:id/branches`;
  write `POST ""`, `PUT /:id`, `POST /probe`, `POST /:id/test`,
  `POST /:id/retrust`; delete `DELETE /:id`. Swagger tag `Credentials`,
  `@Router /credentials/git-repos...`. Handlers pass `actorID` from the gin
  context as today.

- [ ] **Step 1: Write failing route test** in `module_test.go`: each route
  returns 403 without its permission and is reached with it (table-driven,
  mirroring the existing SSH-key route test).
- [ ] **Step 2: Run** `go test ./internal/modules/credentials/ -race -count=1` → FAIL.
- [ ] **Step 3: Implement**: `credentials.New` builds
  `gitrepo.NewService(gitrepo.NewRepo(db), cipher, ssvc, rec)`; mount routes
  with nested groups (do not reuse `crudHandler` mount; Git has extra
  routes). Server wiring: pass `credsModule.GitRepo` into `docker.New`
  (Task 7) and `credsModule.GitRepo.SetInUseCounter(dockerModule.ComposeApp.Repo())`.
- [ ] **Step 4: Run** tests → PASS; `make swag && make swagger-diff` → no unexpected diff beyond the moved paths.
- [ ] **Step 5: Commit** — `feat(credentials): Git repository API`

---

### Task 7: Docker Compose consumes the Git access service

**Files:**
- Delete: `internal/modules/docker/gitrepo/` (remaining files), `internal/modules/docker/gitsrc/`
- Modify: `internal/modules/docker/module.go`, `module_test.go`
- Modify: `internal/modules/docker/composeapp/{service.go,repo.go,handler.go,dto.go,service_test.go}`
- Modify: `internal/modules/docker/deploy/{runner.go,steps.go,fakes_test.go,repo_test.go}`
- Modify: `internal/modules/docker/host/compose_test.go`, `tests/integration/docker_compose_test.go`

**Interfaces:**
- Consumes: `gitrepo.Service` methods `Meta`, `Remote`, `Checkout` (Task 5).
- Produces:
  ```go
  // package composeapp
  type GitSource interface {
      Meta(ctx context.Context, id uint64) (*gitrepo.Meta, error)
      Remote(ctx context.Context, actorID, id uint64, purpose string) (*gitsrc.Remote, map[string]string, error)
      Checkout(ctx context.Context, actorID, id uint64, branch, sha, purpose string) (*gitsrc.Tree, error)
  }
  func NewService(repo *Repo, git GitSource, hosts *host.Service, cipher host.Cipher, rec *audit.Recorder) *Service
  func (r *Repo) CountLiveByRepoID(ctx, tx *gorm.DB, repoID uint64) (int64, error)
  func (r *Repo) DetachDeletedByRepoID(ctx, tx *gorm.DB, repoID uint64) error
  func (s *Service) Repo() *Repo
  func (s *Service) RepoDirs(ctx context.Context, actorID, repoID uint64, branch string) (*RepoDirsResult, error)
  // RepoDirsResult{Branch string; Dirs []string} (json "branch","dirs")
  // package deploy
  func NewRunner(repo *Repo, hosts *host.Service, git composeapp.GitSource, apps *composeapp.Service, cipher host.Cipher) *Runner
  // package docker
  func New(db *gorm.DB, cipher host.Cipher, consumer credentials.Consumer, git composeapp.GitSource, rec *audit.Recorder) *Module
  ```
  Route `GET /docker/compose-apps/repo-dirs?repo_id=&branch=` in the compose
  read group plus nested `RequirePermission(cache, "credentials:git_repo:read")`;
  registered before `/compose-apps/:id`. Purposes unchanged:
  `docker.compose.app.files|status|branch`, `docker.compose.deploy`,
  `docker.compose.repo_dirs`.

- [ ] **Step 1: Update tests to the new seams** — fakes implement
  `GitSource`; add `TestRepoDirs_RequiresGitRepoRead` (403 without
  `credentials:git_repo:read`, 200 with), `TestCountLiveByRepoID_IgnoresDeleted`,
  `TestDetachDeleted_ListStillWorks` (detach then `List` live apps succeeds).
- [ ] **Step 2: Run** `go test -tags dbtest ./internal/modules/docker/... -race -count=1` → FAIL (build).
- [ ] **Step 3: Implement**: replace `repos.Load/Auth/PinObserved` + `s.ls`/
  `s.checkout` with `git.Meta/Remote/Checkout`; `composeapp` and `deploy`
  lose `SetGit` (tests use the fake `GitSource`); move compose-dirs logic to
  `RepoDirs` using `composefs.ComposeDirs` with limit 500; `deploy` packs via
  `composefs.Pack`. Remove Git routes from `mountCompose`.
- [ ] **Step 4: Run** the docker package tests, `go build ./...`, and
  `make test-int` (integration on Colima) → PASS.
- [ ] **Step 5: Run** `make swag && make swagger-diff`, `make test`,
  `make lint` → PASS.
- [ ] **Step 6: Commit** — `refactor(docker): compose uses credentials Git repositories`

---

### Task 8: Frontend — Credentials > Git repositories

**Files:**
- Create: `web/src/api/credentials/git-repo.ts` (base `/credentials/git-repos`; `list/get/create/update/remove/probe/test/retrust/branches`)
- Delete: `web/src/api/docker/git-repo.ts`
- Move: `web/src/views/containers/docker/compose/{GitRepos.vue,GitRepoForm.vue,GitRepos.test.ts,GitRepoForm.test.ts}` → `web/src/views/credentials/git-repos/{List.vue,components/GitRepoEditModal.vue,List.test.ts,components/GitRepoEditModal.test.ts}`
- Modify: `web/src/types/docker.ts` → move Git types to `web/src/types/credentials.ts` (or existing credential types file), `web/src/main.ts`, router/menu component map if it lists components, locales `zh-CN.json`/`en-US.json`

**Interfaces:**
- Produces: `makeGitRepoApi(client)` provided as `gitRepoApi`; types
  `GitRepo`, `GitRepoCreateRequest`, `GitRepoUpdateRequest`,
  `GitRepoListQuery`, `GitBranches`, `GitTestResult`; i18n namespace
  `credentials.git_repo.*` (moved from `docker.git.*`) plus
  `menu.credentials.git_repos` and `perm.credentials.git_repo.*`.
  `v-permission` codes: write actions `credentials:git_repo:write`, delete
  `credentials:git_repo:delete`.

- [ ] **Step 1: Update moved tests**: API base path is
  `/credentials/git-repos`; delete button hidden without
  `credentials:git_repo:delete`; Re-trust and Test need
  `credentials:git_repo:write`. Run `cd web && bun x vitest run src/views/credentials/git-repos` → FAIL.
- [ ] **Step 2: Implement** the move following the `ssh-keys/List.vue`
  list-page layout; keep the SSH-key manage link.
- [ ] **Step 3: Run** the tests, `bun run i18n:check`, `bun run typecheck` → PASS.
- [ ] **Step 4: Commit** — `feat(web): Git repositories under Credentials`

---

### Task 9: Frontend — Compose page and application form

**Files:**
- Modify: `web/src/views/containers/docker/compose/Compose.vue` (apps only; drop `resource` switch and its `usePageState`)
- Modify: `web/src/views/containers/docker/compose/AppForm.vue`, `AppForm.test.ts`
- Modify: `web/src/api/docker/compose-app.ts` (add `repoDirs(repoId, branch)` → `GET /docker/compose-apps/repo-dirs`)
- Modify: `docs/workspace-tabs.md` if it lists the compose `resource` state

**Interfaces:**
- Consumes: `gitRepoApi.list/branches` (Task 8), `repoDirs` (Task 7 route).

- [ ] **Step 1: Write failing tests** in `AppForm.test.ts`:
  directory options come from `composeAppApi.repoDirs`; a
  `<a href="/credentials/git-repos">` "manage" link is rendered;
  when `gitRepoApi.list` rejects with 403 the form shows an error message
  (not an empty picker). Run `bun x vitest run src/views/containers/docker/compose` → FAIL.
- [ ] **Step 2: Implement**; remove `docker.git.*` keys no longer used.
- [ ] **Step 3: Run** `bun run lint && bun run typecheck && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 4: Commit** — `feat(web): compose references credential Git repositories`

---

### Task 10: Documentation

**Files:**
- Modify: `docs/architecture/credentials.md`, `docs/architecture/docker.md`,
  `docs/operations/docker.md`, `docs/testing/docker-compose.md`,
  `AGENTS.md` (Status: latest release v0.1.5, next v0.1.7, schema head
  `00023_create_docker_compose.sql`, next 00024, lineage 00001–00023; move
  Git URL/TOFU invariants under Credentials; error code ranges),
  `docs/history.md` (migration table row "v0.1.7 (unreleased) | 00023";
  v0.1.6 row marked withdrawn with Release, tag and images removed at the
  operator's request; 00022 rewrite noted), `CHANGELOG.md` (Unreleased
  section; v0.1.6 entry marked withdrawn), `docs/operations/recovery.md`,
  `docs/releases/INSTALL.md`, `docs/installation.md`,
  `docs/installation_zh.md` (`VERSION=v0.1.5`)
- Delete: `docs/releases/v0.1.6.md`, `docs/releases/records/v0.1.6.md`

- [ ] **Step 1: Update** each document per the spec's Documentation section.
- [ ] **Step 2: Verify** `grep -rn "docker_git_repos\|/docker/git-repos\|docker:compose:.*repositor" docs AGENTS.md` returns only history entries, and no live link points to the deleted v0.1.6 files (`grep -rn "v0.1.6.md" docs AGENTS.md CHANGELOG.md`).
- [ ] **Step 3: Commit** — `docs: Git repositories under Credentials; withdraw v0.1.6`

---

### Task 11: Final verification

- [ ] **Step 1:** `make test && make test-int && GOTOOLCHAIN=go1.25.0 make lint && make perm-check && make swagger-diff` → all pass.
- [ ] **Step 2:** `cd web && bun run lint && bun run typecheck && bun run i18n:check && bun run test && bun run build` → pass; `web/dist/.gitkeep` still tracked.
- [ ] **Step 3:** Fresh stack on Colima (`docker compose up -d --build`), run
  `scripts/release/smoke.py` assertions for 35 tables and Goose head 23.
- [ ] **Step 4:** Manual pass of `docs/testing/docker-compose.md` with an HTTPS
  token repository and an SSH-key repository; record results separately from
  CI evidence.
- [ ] **Step 5:** Commit any fixes; leave release (v0.1.6 removal, v0.1.7) to
  the operator.
