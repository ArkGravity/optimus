# Docker Compose GitOps Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Deploy docker compose projects to SSH-connected Docker hosts from a Git
repository, with manual up/pull/down, sync status and deployment history.

**Architecture:** Optimus fetches Git server-side (go-git, in-memory), packs the
application directory, uploads it over SSH with `tar`, validates with
`docker compose config`, then runs allow-listed `docker compose` commands over
SSH. Deployments run asynchronously in-process and are recorded in
`docker_compose_deployments`; status combines `ls-remote`, stored revisions and
Engine container labels.

**Tech Stack:** Go 1.25, Gin, GORM, PostgreSQL/goose, `golang.org/x/crypto/ssh`,
`github.com/go-git/go-git/v5` **v5.19.2** (the newest release whose go.mod says
`go 1.25.0`; v5.19.3+ requires Go 1.26), `github.com/docker/docker v28.5.2`;
Vue 3, Ant Design Vue, Pinia, Vitest, Bun.

**Spec:** `docs/superpowers/specs/2026-12-14-docker-compose-gitops-design.md`

## Global Constraints

- Branch `feat/docker-compose-gitops`. **Commit steps run only after the operator
  explicitly authorizes committing**; otherwise leave changes staged/uncommitted
  and report. Never push, open PRs, release or deploy without separate
  authorization.
- `go.mod` stays `go 1.25` with `ignore ./web/node_modules`; `k8s.io/client-go`
  and `k8s.io/apimachinery` stay `v0.30.14`; `helm.sh/helm/v3` stays `v3.15.4`.
  After adding go-git run `go mod tidy` and verify these lines are unchanged.
- Migration is `00022_create_docker_compose.sql`; published migrations 00001–00021
  are immutable.
- Permissions only in `internal/infra/permissions/codes.go`, then
  `make dump-perms` and `make perm-check`.
- Client errors only through `apperr.New`/`apperr.Wrap`; never raw SSH, Git or
  compose text, never secrets.
- Secrets (SSH keys via `credentials.Consumer.GetSSHKey`, tokens/passwords/env via
  the shared vault cipher) are wiped after use and never logged.
- Every mutation audits through the shared `*audit.Recorder`; env changes record
  key names only.
- Remote commands are only those built by `internal/modules/docker/compose`
  constructors; no other code path sends a command string to a host.
- `down` uses `-v` only when `remove_volumes=true` and the request carries
  `confirm_project` equal to the project name.
- Never recursively delete the managed directory.
- zh-CN/en-US locale parity; lowercase/kebab-case frontend paths; code comments in
  English.
- Run `make swag && make swagger-diff` after handler annotations change.
- Limits (constants in `compose/limits.go`): pack total 10 MiB, single file 2 MiB,
  500 files; deployment output cap 64 KiB; deployment overall timeout 10 min;
  `version`/`config` command timeout 60 s; Git operation timeout 60 s;
  synchronous delete teardown 3 min (`TeardownTimeout`).
- Git checkouts are in memory (go-git memory storage + memfs), so there is no
  temporary directory to clean up; the spec's "temp dir under tmp" requirement
  is satisfied by keeping nothing on disk.

## Review Focus

1. **Relative bind-mount data in the managed dir** (`./data:/var/lib/mysql`) must
   survive redeploys and app deletion. Test: Task 7 `TestReplaceManifest_KeepsUnknownFiles`
   and `TestDeleteApp_RemovesOnlyManifestAndEnv`.
2. **Secret values in compose output** (an image pull error echoing an
   interpolated password, or a Git URL with a token) must be redacted before
   persisting. Test: Task 7 `TestRedact_EnvValuesAndToken`.
3. **Optimus restarts mid-deployment** leave rows `running`; on startup they must
   become `failed` with `interrupted`, and a new deployment must be accepted.
   Test: Task 7 `TestFailInterrupted_UnblocksApp`.
4. **Hostile repository content** (symlink to `/etc`, `../` path, a file named
   `-rf`, file names with spaces or quotes) must be rejected before any byte
   reaches the host. Test: Task 4 `TestPack_RejectsUnsafeEntries`.
5. **Host key changes** (host rebuilt) must fail closed with a clear "host key
   changed" error and recover via re-trust, for both Docker hosts and Git SSH.
   Tests: Task 2 `TestDial_PinnedMismatchRefused`, Task 4 `TestGitSSH_HostKeyMismatch`.

---

## File Structure

Backend (`internal/modules/docker/`):

- `client/dialer.go` (modify): host-key callback with pinning; `DialSSH` export.
- `client/remote.go` (create): run one allow-listed command over an SSH session.
- `compose/command.go`, `compose/limits.go`, `compose/redact.go` (create):
  allow-listed command builders, constants, output redaction.
- `gitsrc/` (create): go-git wrapper — `remote.go` (ls-remote, fetch),
  `auth.go` (SSH/HTTPS auth + TOFU), `pack.go` (tar packing + manifest),
  `scan.go` (compose dirs and compose files).
- `gitrepo/` (create): `dto.go`, `repo.go`, `service.go`, `handler.go` for
  Git repository CRUD.
- `composeapp/` (create): `dto.go`, `repo.go`, `service.go`, `handler.go`,
  `status.go` for applications, env and status.
- `deploy/` (create): `repo.go`, `runner.go`, `steps.go`, `handler.go` for
  deployments and teardown.
- `host/service.go`, `host/handler.go` (modify): fingerprint pin/retrust,
  delete refusal when live apps reference the host.
- `host/inuse/inuse.go` (modify): `CountGitReposBySSHKeyID`,
  `DetachDeletedGitReposBySSHKeyID`.
- `module.go` (modify): wiring and routes.

Elsewhere: `migrations/00022_create_docker_compose.sql`,
`migrations/embed_test.go`, `internal/models/docker_compose.go`,
`internal/models/docker_host.go`, `internal/infra/errors/codes.go` + `errors.go`,
`internal/infra/permissions/codes.go`,
`internal/modules/credentials/sshkey/service.go`, `cmd/optimus/server.go`,
`docs/operations/docker.md`, `docs/permissions.md`, `api/docs/*`,
`docs/api/swagger.json`.

Frontend (`web/src/`): `types/docker.ts`, `api/docker/git-repo.ts`,
`api/docker/compose-app.ts`, `main.ts`, `views/containers/sections.ts`,
`views/containers/Docker.vue`, `views/containers/docker/compose/*.vue`,
`views/containers/docker/Hosts.vue`, `router/static-routes.ts`,
`locales/zh-CN.json`, `locales/en-US.json`.

---

### Task 1: Schema, models, error codes, permissions

**Files:**
- Create: `migrations/00022_create_docker_compose.sql`, `internal/models/docker_compose.go`
- Modify: `migrations/embed_test.go`, `internal/models/docker_host.go`,
  `internal/infra/errors/codes.go`, `internal/infra/errors/errors.go`,
  `internal/infra/errors/codes_test.go`, `internal/infra/permissions/codes.go`,
  `docs/permissions.md`, `web/src/locales/{zh-CN,en-US}.json` (`perm.docker.compose.*`)
- Test: `internal/modules/docker/gitrepo/migration_test.go` (`//go:build dbtest`)

**Interfaces:**
- Produces models `models.DockerGitRepo` (table `docker_git_repos`),
  `models.DockerComposeApp` (`docker_compose_apps`),
  `models.DockerComposeDeployment` (`docker_compose_deployments`); field
  `DockerHost.HostKeyFingerprint *string`.
- Produces error codes (all `apperr.Code`):
  `CodeDockerComposeInUse = 44002` (409), `CodeDockerComposeProjectExists = 44003` (409),
  `CodeDockerDeploymentBusy = 44004` (409), `CodeDockerHostKeyMismatch = 44106` (409),
  `CodeDockerGitUnreachable = 44201` (500), `CodeDockerGitAuthFailed = 44202` (500),
  `CodeDockerGitRefNotFound = 44203` (404), `CodeDockerComposeInvalid = 44204` (422),
  `CodeDockerComposeUnavailable = 44205` (422), `CodeDockerCommandFailed = 44206` (500).
- Produces permissions `docker:compose:read|write|deploy` (category `docker`).

- [ ] **Step 1: Write failing tests.** Extend `TestEmbeddedFreshBaselineLayout`
  names with `"create_docker_compose"` and `require.Len(t, collected, 22)`. Add
  `codes_test.go` assertions for each code value and HTTP status listed above.
  Add dbtest `TestMigration_DockerCompose` asserting: the three tables exist;
  `docker_hosts.host_key_fingerprint` exists; inserting two `pending`
  deployments for one app fails (partial unique index); inserting two live apps
  with the same `(host_id, project_name)` fails, but succeeds when the first has
  `deleted_at` set; a `token` repo with `ssh_key_id` set violates the auth check;
  down→up round-trip works (`goose.Down` then `Up`).
- [ ] **Step 2: Run** `go test ./migrations/ ./internal/infra/errors/` → FAIL;
  `go test -tags dbtest ./internal/modules/docker/gitrepo/ -run TestMigration` → FAIL.
- [ ] **Step 3: Write the migration** with the columns in the spec's Data section.
  Pinned details: `docker_git_repos_auth_shape` check — `none`: no key, no token;
  `ssh_key`: key set, token null; `token`: key null, token not null (skipped when
  `deleted_at IS NOT NULL`); `docker_compose_apps.env_keys TEXT[] NOT NULL DEFAULT '{}'`,
  `env_enc BYTEA`, `env_revision INTEGER NOT NULL DEFAULT 0`,
  `last_deployed_env_revision INTEGER`, `runtime_state VARCHAR(16) NOT NULL DEFAULT 'not_deployed'`,
  `ever_deployed BOOLEAN NOT NULL DEFAULT FALSE`; unique indexes
  `docker_git_repos_name_unique`, `docker_compose_apps_name_unique`,
  `docker_compose_apps_host_project_unique ON (host_id, project_name)` — all
  `WHERE deleted_at IS NULL`; `docker_compose_deployments_active_unique ON (app_id)
  WHERE status IN ('pending','running')`; deployments `app_id` FK to apps
  `ON DELETE CASCADE` (apps are soft-deleted, so history stays); JSONB columns
  `services`, `volumes`, `manifest` default `'{}'`/`'[]'`. Down drops the three
  tables and the column.
- [ ] **Step 4: Add models, codes (+ `HTTPStatus` mapping), permissions** with
  descriptions "Read Docker compose repositories, applications and deployments",
  "Manage Docker compose repositories, applications and environment",
  "Deploy, pull and stop Docker compose applications". Add matching
  `perm.docker.compose.{read,write,deploy}` locale strings in both locales. Run
  `make dump-perms`. Seed needs no change: viewer gets `%:read`, editor gets all
  non-system codes.
- [ ] **Step 5: Run** the Step 2 commands plus `make perm-check` → PASS.
- [ ] **Step 6: Commit** (after authorization): `feat(docker): add compose GitOps schema, codes and permissions`.

### Task 2: Docker host key pinning (TOFU)

**Files:**
- Modify: `internal/modules/docker/client/dialer.go`, `client/dialer_test.go`,
  `host/service.go`, `host/handler.go`, `host/dto.go`, `host/repo.go`,
  `host/service_test.go`, `module.go`

**Interfaces:**
- Produces in `client`: `KindHostKey` (new `Kind`, safe message
  `"SSH host key changed"`, mapped by `AppError` to `CodeDockerHostKeyMismatch`,
  key `docker.host.host_key_mismatch`);
  `func Fingerprint(key ssh.PublicKey) string` (returns `ssh.FingerprintSHA256`);
  `Material` unchanged; `SSHConfig(h, m)` now uses `hostKeyCallback(h.HostKeyFingerprint, observed *string)`;
  `func Dial(ctx, h, m) (*dockerclient.Client, func(), error)` unchanged signature;
  `func DialSSH(ctx context.Context, h *models.DockerHost, m Material) (*ssh.Client, string, error)`
  returning the observed fingerprint.
- Produces `host.Service.Retrust(ctx, actorID uint64, ip, ua string, id uint64) error`
  (clears the stored fingerprint; audits `docker.host.retrust`) and
  `host.Service.SSHConnect(ctx, actorID, hostID uint64, purpose string) (*models.DockerHost, *ssh.Client, error)`
  used by later tasks (loads material, dials, pins on first success, wipes material).
- `Summary` gains `host_key_fingerprint string` (public, not secret).

- [ ] **Step 1: Write failing tests** in `dialer_test.go` using `startFakeSSH`:
  `TestDial_FirstConnectReportsFingerprint` (nil stored → success, observed equals
  the fake server's `Fingerprint`); `TestDial_PinnedMatchSucceeds`;
  `TestDial_PinnedMismatchRefused` (stored `"SHA256:other"` → error with
  `Classify(err) == KindHostKey`, `AppError` code 44106). In `service_test.go`:
  `TestConnect_PinsFingerprintOnFirstSuccess` (row updated once; second connect
  does not rewrite) and `TestRetrust_ClearsFingerprintAndAudits`.
- [ ] **Step 2: Run** `go test ./internal/modules/docker/... -run 'Fingerprint|Pinned|Retrust|Pins' -race` → FAIL.
- [ ] **Step 3: Implement.** `HostKeyCallback`: if stored fingerprint is nil,
  record the observed fingerprint and accept; otherwise compare in constant time
  and return `&Error{Kind: KindHostKey}` on mismatch. `Connect` and `SSHConnect`
  persist the fingerprint only when it was nil and the dial succeeded
  (`UPDATE ... WHERE id=? AND host_key_fingerprint IS NULL`). Probe (unsaved
  hosts) returns the fingerprint in `TestResult.HostKeyFingerprint` and does not
  persist. Create stores the probe's fingerprint. Remove the old
  "planned follow-up" comment. Route `POST /docker/hosts/:id/retrust` in the
  write group with Swagger annotations.
- [ ] **Step 4: Run** Step 2 command plus `go test ./internal/modules/docker/... -race -count=1` → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): pin SSH host keys on first use`.

### Task 3: Allow-listed remote commands

**Files:**
- Create: `internal/modules/docker/client/remote.go`, `compose/command.go`,
  `compose/limits.go`, `compose/redact.go`, `compose/command_test.go`,
  `compose/redact_test.go`, `client/remote_test.go`
- Modify: `client/dialer_test.go` (fake server gains `session` channels with
  `exec` requests that run a handler func registered by the test)

**Interfaces:**
- Produces in `compose`:
  `type Target struct { Project, Dir, Socket string }`;
  `type Command struct { /* unexported argv and env */ }` with
  `func (c Command) String() string` (single-quote shell rendering, `'` → `'\''`,
  env prefix `DOCKER_HOST='unix://<socket>'`);
  constructors `Version(socket string) Command`, `Config(t Target) Command`
  (`docker compose -p P --project-directory D config --format json`),
  `Pull(t)`, `Up(t)` (`up -d --remove-orphans`), `Down(t Target, removeVolumes bool)`,
  `Extract(stagingDir string) Command` (`mkdir -p -- S && tar -x -f - -C S`),
  `Replace(staging, dir string, remove []string) Command`
  (`mkdir -p -- D && rm -f -- D/'a' ... && cp -Rp -- S/. D/ && rm -rf -- S`),
  `RemoveFiles(dir string, files []string) Command`;
  validators `ValidProject(string) bool` (`^[a-z0-9][a-z0-9_-]*$`, ≤ 63),
  `ValidRelPath(string) bool` (`^[A-Za-z0-9._@+-]+(/[A-Za-z0-9._@+-]+)*$`, no `.`
  or `..` segment, no segment starting with `-`), `ValidAbsDir(string) bool`
  (`^/[A-Za-z0-9._/-]+$`, no `..`); `StagingDir(root, project string, depID uint64) string`
  = `<root>/.staging/<project>-<depID>` and `ManagedDir(root, project) string`;
  `const DefaultRoot = "/opt/optimus/compose"`.
  Constructors panic on invalid tokens (callers validate first; a panic is a
  programming error caught by tests).
- Produces `func Redact(out []byte, secrets [][]byte) []byte` (replaces every
  secret of length ≥ 4 with `******`, then truncates to `MaxOutputBytes` with a
  `\n[output truncated]` suffix).
- Produces in `client`: `type RunResult struct { Stdout, Stderr []byte; ExitCode int }`;
  `func Run(ctx context.Context, c *ssh.Client, cmd compose.Command, stdin io.Reader, limit int) (*RunResult, error)`
  (one session per call; stdout/stderr each capped at `limit`; ctx expiry closes
  the session and returns `KindTimeout`). `client` imports `compose` only for
  the `Command` type.

- [ ] **Step 1: Write failing tests.** `TestUp_RendersExactArgv` expects
  `DOCKER_HOST='unix:///var/run/docker.sock' docker compose -p 'web' --project-directory '/opt/optimus/compose/web' up -d --remove-orphans`;
  `TestDown_VolumesFlagOnlyWhenRequested`; `TestValidators` table (accept
  `apps/nginx/compose.yaml`, reject `../x`, `a/./b`, `-rf`, `a b`, `a'b`, empty);
  `TestConstructors_PanicOnInvalidToken`; `TestReplace_QuotesEveryPath`;
  `TestRedact_EnvValuesAndToken` (value `s3cr3t-pw` and token `ghp_abc123` both
  replaced; value `abc` left; output > 64 KiB truncated with suffix);
  `TestRun_CapturesExitCodeAndStdin` and `TestRun_TimeoutClosesSession` against
  the fake server.
- [ ] **Step 2: Run** `go test ./internal/modules/docker/compose/ ./internal/modules/docker/client/ -race` → FAIL.
- [ ] **Step 3: Implement** the constructors, validators, `Redact` and `Run`.
- [ ] **Step 4: Run** Step 2 → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): add allow-listed remote compose commands`.

### Task 4: Git source (go-git) and packing

**Files:**
- Modify: `go.mod`, `go.sum` (add `github.com/go-git/go-git/v5 v5.19.2`)
- Create: `internal/modules/docker/gitsrc/{auth.go,remote.go,pack.go,scan.go}` and tests

**Interfaces:**
- Produces:
  `type Auth struct { Kind string /* none|ssh_key|token */; PrivateKey, Passphrase, Token []byte; Username string; PinnedHostKey *string }` with `Wipe()`;
  `type Remote struct { Branches []string; DefaultBranch string; HostKeyFingerprint string }`;
  `func LsRemote(ctx context.Context, url string, a Auth) (*Remote, map[string]string /* branch→sha */, error)`;
  `func Checkout(ctx context.Context, url, branch, sha string, a Auth) (billy.Filesystem, string /* resolved sha */, error)`
  — in-memory (`memory.NewStorage()` + `memfs.New()`); empty `sha` = branch HEAD
  via shallow single-branch clone; a non-HEAD `sha` uses a full single-branch
  clone then checkout; missing → `CodeDockerGitRefNotFound`;
  `func ComposeDirs(fs billy.Filesystem, limit int) ([]string, error)` (dirs containing
  `compose.yaml|compose.yml|docker-compose.yaml|docker-compose.yml`, sorted, root as `.`);
  `func ComposeFiles(fs billy.Filesystem, dir string) ([]File, error)` with
  `type File struct { Path, Content string }` (only those four names, ≤ 1 MiB);
  `func Pack(fs billy.Filesystem, dir string, env []byte) (tarball []byte, manifest []string, err error)`
  — walks `dir`, rejects symlinks, invalid `ValidRelPath` names, files > 2 MiB,
  > 500 files, total > 10 MiB (all `CodeDockerComposeInvalid` with a key naming the
  rule); writes regular files with their Git mode and, when `env` is non-nil, a
  `.env` entry with mode 0600 that is **not** added to `manifest`; a repo `.env`
  is merged instead (vault keys win) and the merged content is the one written.
- Errors map to `CodeDockerGitUnreachable`, `CodeDockerGitAuthFailed`,
  `CodeDockerGitRefNotFound`, `CodeDockerHostKeyMismatch` (key
  `docker.git.host_key_mismatch`) with safe messages only.
- SSH user comes from the URL (`git@…`), defaulting to `git`. HTTPS token uses
  `http.BasicAuth{Username: a.Username or "git", Password: token}`. The SSH host
  key callback applies the same TOFU rule as Task 2 and reports the observed
  fingerprint.

- [ ] **Step 1: Write failing tests** using a local bare repo created in
  `t.TempDir()` with go-git (`file://` URL, no network):
  `TestLsRemote_ListsBranchesAndHead`, `TestCheckout_HeadAndOlderSHA`,
  `TestCheckout_UnknownSHA_RefNotFound`, `TestComposeDirs_FindsAllNames`,
  `TestPack_ManifestExcludesEnvAndEnvIs0600`, `TestPack_MergesRepoEnvVaultWins`,
  `TestPack_RejectsUnsafeEntries` (symlink, `-rf`, `a b`, 3 MiB file, 501 files),
  and `TestGitSSH_HostKeyMismatch` exercising the host-key callback directly
  with two generated keys.
- [ ] **Step 2: Run** `go test ./internal/modules/docker/gitsrc/ -race` → FAIL.
- [ ] **Step 3: Implement**, then `go mod tidy`; verify with
  `grep -E '^go |client-go|apimachinery|helm.sh/helm' go.mod` that the pins are unchanged.
- [ ] **Step 4: Run** Step 2 plus `go build ./...` → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): add in-memory Git source and safe packing`.

### Task 5: Git repository CRUD

**Files:**
- Create: `internal/modules/docker/gitrepo/{dto.go,repo.go,service.go,handler.go}` and tests
- Modify: `host/inuse/inuse.go`, `internal/modules/credentials/sshkey/service.go`

**Interfaces:**
- Consumes: `gitsrc.LsRemote/Checkout/ComposeDirs`, `credentials.Consumer`, `host.Cipher`.
- Produces `gitrepo.Service` with
  `List/Get/Create/Update/Delete/Probe/Test/Retrust/Branches/ComposeDirs`
  (signatures mirror `host.Service`: `(ctx, actorID uint64, ip, ua string, …)` for
  mutations) and
  `func (s *Service) Auth(ctx context.Context, actorID uint64, r *models.DockerGitRepo, purpose string) (gitsrc.Auth, error)`
  plus `func (s *Service) PinIfUnset(ctx context.Context, id uint64, fp string) error`
  for later tasks. DTO `Summary` fields: id, name, description, url, auth_type,
  ssh_key_id, ssh_key_name, username, has_token, host_key_fingerprint,
  last_checked_at, last_check_ok, last_check_error, created_at, updated_at.
- Produces `inuse.CountGitReposBySSHKeyID` and `inuse.DetachDeletedGitReposBySSHKeyID`.

- [ ] **Step 1: Write failing tests** (unit with fakes; dbtest for repo):
  `TestCreate_InfersAuthMismatchRejected` (`https://` + `ssh_key` → validation
  key `docker.git_repo.auth_scheme_mismatch`); `TestCreate_ProbesAndFailsClosed`;
  `TestCreate_PinsFingerprintFromProbe`; `TestUpdate_EmptyTokenKeepsStored`;
  `TestGet_NeverReturnsToken`; `TestDelete_RefusedWhileLiveAppsReference`
  (`CodeDockerComposeInUse`); `TestSSHKeyDelete_RefusedByLiveGitRepo` in the
  sshkey service tests (`CodeDockerComposeInUse`, key
  `credentials.ssh_key.in_use_by_git_repos`); audit actions
  `docker.git_repo.create|update|delete|retrust`.
- [ ] **Step 2: Run** `go test ./internal/modules/docker/gitrepo/ ./internal/modules/credentials/... -race` → FAIL.
- [ ] **Step 3: Implement.** The URL must be `ssh://`, scp-like `user@host:path`,
  or `https://`, ≤ 512 chars, with no embedded password. SSH key material comes from
  `consumer.GetSSHKey(credentials.WithActor(ctx, actorID), id, "docker.compose.git."+op)`.
  The sshkey delete checks Docker hosts first, then Git repos, in the same
  transaction.
- [ ] **Step 4: Run** Step 2 → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): manage compose Git repositories`.

### Task 6: Compose applications, environment and status

**Files:**
- Create: `internal/modules/docker/composeapp/{dto.go,repo.go,service.go,handler.go,status.go}` and tests
- Modify: `host/service.go` (Delete refuses when live apps reference the host)

**Interfaces:**
- Consumes: `gitrepo.Service.Auth`, `gitsrc.LsRemote/Checkout/ComposeFiles`,
  `host.Service.Connect` (Engine), `host.Cipher`.
- Produces `composeapp.Service`:
  `Create(ctx, actorID, ip, ua, CreateRequest) (*Detail, error)` —
  validates `compose.ValidProject`, `compose.ValidRelPath(path)` (or `.`), that the
  branch exists (`LsRemote`), and that no container on the host has label
  `com.docker.compose.project=<name>` (`CodeDockerComposeProjectExists`);
  `Update` — `host_id`/`project_name` rejected when `ever_deployed`
  (key `docker.compose_app.immutable_after_deploy`);
  `PutEnv(ctx, actorID, ip, ua, id uint64, vars map[string]string) (*EnvKeys, error)` —
  keys match `^[A-Za-z_][A-Za-z0-9_]*$`, ≤ 200 keys, values ≤ 8 KiB; seals JSON,
  sets `env_keys` sorted, increments `env_revision`; audit payload `{keys}`;
  `Files(ctx, actorID, id uint64, ref string /* head|deployed|<sha> */) (*FilesResponse, error)`;
  `Status(ctx, actorID, id uint64) (*StatusResponse, error)`;
  `EnvSecrets(ctx, app *models.DockerComposeApp) (map[string]string, error)` (for Task 7).
- `composeapp.Repo` helpers used by Task 7:
  `MarkDeployed(ctx context.Context, tx *gorm.DB, appID uint64, sha string, envRevision int) error`
  (sets SHA, env revision, `runtime_state=deployed`, `ever_deployed=true`, `last_deploy_status=succeeded`),
  `MarkRuntime(ctx context.Context, tx *gorm.DB, appID uint64, state, lastStatus string) error`,
  `GetLive(ctx context.Context, id uint64) (*models.DockerComposeApp, error)`,
  `SoftDeleteTx(ctx context.Context, tx *gorm.DB, id uint64) error`.
- `StatusResponse{ Status string; Reasons []string; HeadSHA, DeployedSHA string; Services []ServiceStatus; LastDeployment *LastDeployment }`
  where `LastDeployment{ ID uint64; Action, Status, CommitSHA string; FinishedAt *time.Time }`
  is read directly from `docker_compose_deployments` (composeapp does not import deploy)
  with status values `synced|out_of_sync|stopped|not_deployed|unknown` and reasons
  `new_commit|env_changed|runtime_drift|git_unreachable|host_unreachable`.
  `func computeStatus(in statusInput) (string, []string)` is a pure function in `status.go`.
- `Detail` never includes env values; it includes `env_keys`.

- [ ] **Step 1: Write failing tests**: `TestComputeStatus` table (not deployed;
  synced; new commit; env changed; runtime drift by missing service, by image
  mismatch; stopped; Git error → unknown + `git_unreachable`; both changed →
  two reasons); `TestCreate_RefusesExistingProjectOnHost`;
  `TestCreate_RefusesUnknownBranch`; `TestUpdate_HostImmutableAfterDeploy`;
  `TestPutEnv_KeysOnlyInResponseAndAudit`; `TestPutEnv_BumpsRevision`;
  `TestHostDelete_RefusedWhileLiveApps` (`CodeDockerComposeInUse`).
- [ ] **Step 2: Run** `go test ./internal/modules/docker/composeapp/ ./internal/modules/docker/host/ -race` → FAIL.
- [ ] **Step 3: Implement.** Runtime status lists containers with filter label
  `com.docker.compose.project=<name>` (`All: true`), groups by
  `com.docker.compose.service`, and compares service set and `Image` with the
  last successful deployment's `services`.
- [ ] **Step 4: Run** Step 2 → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): add compose applications, env and status`.

### Task 7: Deployment runner, steps and teardown

**Files:**
- Create: `internal/modules/docker/deploy/{repo.go,runner.go,steps.go,handler.go}` and tests

**Interfaces:**
- Consumes: Task 2 `host.Service.SSHConnect`, Task 3 `client.Run` and the
  `compose` constructors, Task 4 `gitsrc.Checkout/Pack`, Task 6
  `composeapp.Service.EnvSecrets` and `composeapp.Repo.MarkDeployed/MarkRuntime/GetLive/SoftDeleteTx`.
- Produces `deploy.Runner`:
  `Enqueue(ctx context.Context, actorID uint64, ip, ua string, appID uint64, req CreateRequest) (*Summary, error)`
  with `CreateRequest{ Action string /* up|pull|down */; CommitSHA string; RemoveVolumes bool; ConfirmProject string }`
  — inserts `pending` (unique violation → `CodeDockerDeploymentBusy`), audits
  `docker.compose.deploy.<action>` (or `docker.compose.down_volumes` when
  removing volumes), then starts `go r.run(context.WithoutCancel(ctx), id)`;
  `pull` without a prior successful `up` → validation
  `docker.compose_app.not_deployed`;
  `FailInterrupted(ctx context.Context) error` (pending/running → failed,
  error `interrupted`, `finished_at=now`);
  `Teardown(ctx context.Context, actorID uint64, ip, ua string, appID uint64, req DeleteRequest) (*DeleteResult, error)`
  with `DeleteRequest{ Mode string /* teardown|detach */; RemoveVolumes bool; ConfirmProject string }`
  and `DeleteResult{ LeftoverNote bool }`;
  `List/Get` deployments for an app.
- Step behavior (`steps.go`):
  - up: claim → resolve SHA (`req.CommitSHA` or branch HEAD) → `Checkout` → `Pack`
    (with `EnvSecrets` as `.env`) → `Version` (missing plugin → `CodeDockerComposeUnavailable`)
    → upload with `Extract(staging)` and the tarball on stdin → `Config` on staging
    (exit ≠ 0 or any service with `build` → `CodeDockerComposeInvalid`; record
    `services` and the non-external `volumes`) → `Replace(staging, managed, previousManifest − newManifest)`
    → `Pull` → `Up`. Success sets the app's `last_deployed_sha`,
    `last_deployed_env_revision`, `runtime_state=deployed`, `ever_deployed=true`,
    `last_deploy_status=succeeded`.
  - pull: `Pull` in managed.
  - down: `Down(t, removeVolumes)` in managed → `runtime_state=stopped`.
  - Every command output goes through `compose.Redact` with env values, the Git
    token and the SSH password; the step log is appended as
    `$ <step name>\n<redacted output>`; nothing is logged with secrets.
  - Teardown `teardown` mode: synchronous `down` (+ `-v` when confirmed), then
    `RemoveFiles(managed, lastManifest + ".env")`, soft-delete the app, and audit
    `docker.compose_app.delete`. Host unreachable → `CodeDockerHostUnreachable`.
    `detach` mode only soft-deletes and audits `docker.compose_app.detach`.
    `LeftoverNote` is always true for teardown, since the directory is never removed.
- `remove_volumes` without `confirm_project == project_name` → validation
  `docker.compose.confirm_project_required`.

- [ ] **Step 1: Write failing tests** with fakes for `SSHConnect`/`Run`/`Checkout`
  (record commands, return scripted results):
  `TestUp_RunsStepsInOrder` (version, extract, config, replace, pull, up);
  `TestUp_BuildServiceRejectedBeforeReplace` (no replace/pull/up issued);
  `TestUp_ConfigFailureLeavesRunningProject`;
  `TestReplaceManifest_KeepsUnknownFiles` (removed list = old − new only);
  `TestDown_RemoveVolumesRequiresConfirm`; `TestPull_RequiresPriorDeploy`;
  `TestEnqueue_BusyWhenActive`; `TestFailInterrupted_UnblocksApp`;
  `TestRedact_AppliedToPersistedOutput`;
  `TestDeleteApp_RemovesOnlyManifestAndEnv`;
  `TestDeleteApp_DetachWhenHostUnreachable`; `TestDeploymentTimeoutMarksFailed`
  (an injected clock or a short timeout).
- [ ] **Step 2: Run** `go test ./internal/modules/docker/deploy/ -race` → FAIL.
- [ ] **Step 3: Implement.** Claim with
  `UPDATE docker_compose_deployments SET status='running', started_at=now() WHERE id=? AND status='pending'`
  (0 rows → return). Finalize with `context.WithoutCancel` and a 10 s budget
  (the pattern in `assets/sync/engine.go` `finishRun`).
- [ ] **Step 4: Run** Step 2 → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): run compose deployments`.

### Task 8: Routes, wiring, Swagger, operator docs

**Files:**
- Modify: `internal/modules/docker/module.go`, `module_test.go`,
  `cmd/optimus/server.go`, `docs/operations/docker.md`, `api/docs/*`, `docs/api/swagger.json`
- Test: `tests/integration/docker_compose_test.go` (`//go:build dbtest`)

**Interfaces:**
- `docker.New(...)` signature unchanged; `Module` gains `GitRepo`, `ComposeApp`, `Deploy`.
- `func (m *Module) Start(ctx context.Context) error` calls `Deploy.FailInterrupted`;
  `server.go` calls it after migrations and before serving.
- Routes (spec API section). Nested groups (never variadic middleware):
  reads = `docker:environment:read` ⊃ `docker:compose:read`; repo/app/env
  mutations = read groups ⊃ `docker:compose:write`; deployments POST = read groups ⊃
  `docker:compose:deploy`; app DELETE = read ⊃ write ⊃ deploy;
  `/hosts/:id/retrust` stays under `docker:environment:write`. App delete takes
  query `mode=teardown|detach&remove_volumes=bool&confirm_project=`.

- [ ] **Step 1: Write failing tests.** `module_test.go`
  `TestRoutes_ComposePermissionMatrix`: compose-only user → 403 on every compose
  route; env-read+compose-read → 200 on GETs and 403 on POST deployments;
  +deploy → HTTP 200 envelope whose data is the `pending` deployment summary on
  POST deployments. Integration test
  `TestCompose_CRUDAndInUseRefusals` (repo with SSH key → key delete refused;
  app → host and repo delete refused; app detach → both deletable).
- [ ] **Step 2: Run** `go test ./internal/modules/docker/ -race` and
  `make test-int` (Colima Docker) → FAIL.
- [ ] **Step 3: Implement** wiring and Swagger annotations; run `make swag`.
  Update `docs/operations/docker.md`: compose v2 plugin prerequisite, the SSH
  user's write access to `/opt/optimus/compose` and the Docker socket, `.env`
  semantics and merge rule, bind-mount behaviour and what `remove volumes` does
  and does not delete, host-key pinning and re-trust.
- [ ] **Step 4: Run** Step 2 plus `make lint` (`GOTOOLCHAIN=go1.25.0 make lint`
  if the local Go is ≥ 1.27), `make swagger-diff`, `make perm-check`, `make test` → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(docker): expose compose GitOps API`.

### Task 9: Frontend — Compose section, repositories and applications list

**Files:**
- Modify: `web/src/types/docker.ts`, `web/src/main.ts`,
  `web/src/views/containers/sections.ts`, `web/src/views/containers/Docker.vue`,
  `web/src/router/static-routes.ts`, `web/src/router/guards.test.ts`, locales
- Create: `web/src/api/docker/git-repo.ts`, `web/src/api/docker/compose-app.ts`,
  `web/src/views/containers/docker/compose/{Compose.vue,GitRepos.vue,GitRepoForm.vue,Apps.vue,AppForm.vue}` and `*.test.ts`

**Interfaces:**
- `makeDockerGitRepoApi(client)` provided as `dockerGitRepoApi`;
  `makeDockerComposeAppApi(client)` provided as `dockerComposeAppApi` (methods:
  `list, get, create, update, remove(id, {mode, remove_volumes, confirm_project}), status, files, putEnv, deploy, deployments, deployment`).
- `dockerSections` gains `{ key: 'compose', label: 'docker.sections.compose', permissions: ['docker:compose:read'] }`.
  Its static route meta is `{ permission: 'docker:environment:read', permissionsAny: ['docker:compose:read'], dockerSection: 'compose' }`
  (both checks apply in `guards.ts`).

- [ ] **Step 1: Write failing tests:** a guards test for `/containers/docker/compose`
  (env-read alone → denied; env-read + compose-read → allowed);
  `GitRepoForm.test.ts` (auth preselected from the URL: `git@x:y.git` → ssh_key,
  `https://` → none; mismatch shows a validation error; SSH key options load from
  `sshKeyApi.list`; no username field in SSH mode; Test shows the fingerprint;
  Save calls probe first); `Apps.test.ts` (stored status badge; actions hidden
  without `docker:compose:deploy`; a per-row "check" calls `status`).
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/containers src/router` → FAIL.
- [ ] **Step 3: Implement** following `Hosts.vue`/`HostForm.vue` patterns (no
  card title, create button in the filter row, resource switch above the toolbar
  with `Applications | Git Repositories`). `AppForm` loads branches
  (`/git-repos/:id/branches`) and directories (`/git-repos/:id/compose-dirs`).
  Add all new keys to both locales.
- [ ] **Step 4: Run** `bun run lint && bun run typecheck && bun run i18n:check && bun run test` → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(web): add Docker compose repositories and applications`.

### Task 10: Frontend — application detail, deploy dialogs, host re-trust

**Files:**
- Create: `web/src/views/containers/docker/compose/{AppDetail.vue,DeployDialog.vue,DownDialog.vue,EnvEditor.vue,Deployments.vue}` and tests
- Modify: `web/src/router/static-routes.ts` (route `containers/docker/compose/:id(\\d+)`
  with the same meta as the Compose section), `views/containers/docker/Hosts.vue`
  (fingerprint column and a re-trust action under `docker:environment:write`), locales

**Interfaces:** consumes the Task 9 API clients only.

- [ ] **Step 1: Write failing tests:** `DownDialog.test.ts` — remove-volumes is
  unchecked by default; when checked it lists the named volumes from the last
  deployment, states that external volumes and bind mounts are kept, and disables
  OK until the typed project name matches; the request carries `remove_volumes`
  and `confirm_project`. The same holds for the delete dialog in teardown mode,
  plus a "remove from Optimus only" option. `EnvEditor.test.ts` — values are
  never prefilled, and the response shows only keys. `Deployments.test.ts` —
  polls every 3 s while the latest deployment is pending or running and stops
  when it finishes or the component unmounts. `AppDetail.test.ts` — tabs render,
  and the Compose file toggle switches between `ref=deployed` and `ref=head`.
- [ ] **Step 2: Run** `cd web && bun x vitest run src/views/containers/docker` → FAIL.
- [ ] **Step 3: Implement.** The Services tab reuses the existing container detail
  drawer from `Containers.vue`. Do not cache deployment output or env in
  workspace state (`docs/workspace-tabs.md`).
- [ ] **Step 4: Run** `bun run lint && bun run typecheck && bun run i18n:check && bun run test && bun run build` → PASS.
- [ ] **Step 5: Commit** (after authorization): `feat(web): add compose application detail and deployments`.

### Task 11: End-to-end smoke and records

**Files:**
- Create: `scripts/docker-compose-smoke.md` (manual checklist)
- Modify: `AGENTS.md` (Status: unreleased feature branch, schema head 00022, next 00023),
  `CHANGELOG.md` (Unreleased section), this plan (evidence)

- [ ] **Step 1:** Start Colima (`colima start --runtime docker --kubernetes`), then
  verify `colima status`, `docker info` and `docker compose version`.
- [ ] **Step 2:** Run a disposable SSH-enabled Docker host container (sshd and the
  docker CLI with the compose plugin, bind-mounting Colima's socket reported by
  `colima status`) on a loopback port, and a local bare Git repository served over
  SSH or `file://` from the Optimus process. Use a sample app
  `apps/web/compose.yaml` with `nginx:1.27-alpine`, a named volume and `./data`
  bind mount.
- [ ] **Step 3:** Through the UI: add the host, the repo (SSH key), and the app;
  Deploy → `synced`; commit an image-tag change → `out_of_sync` with `new_commit`
  → Deploy → `synced`; write a file into `./data`, redeploy, and confirm the file
  survives; Down without volumes → `stopped`, volume exists; Down with volumes
  (typed confirmation) → named volume gone, `./data` file still present; Delete
  (teardown) → manifest files and `.env` gone, `data/` kept.
- [ ] **Step 4:** Clean up the smoke containers, volumes and repos; record the
  results here and in the checklist. Do not stop or delete Colima's shared cluster.
- [ ] **Step 5:** Run the full gate: `make lint test test-int swagger-diff perm-check`
  and the web checks → PASS. Record the outputs.
- [ ] **Step 6: Commit** (after authorization): `docs(docker): record compose GitOps verification`.

## Execution evidence (2026-12-15)

Local Colima smoke of the uncommitted `feat/docker-compose-gitops` working tree,
API-driven (`curl`/`jq` against `/api/v1`); checklist:
`scripts/docker-compose-smoke.md`. Fixture/local evidence only; it does not
replace operator acceptance.

Runtime: Colima (macOS Virtualization.Framework, aarch64, docker runtime,
Kubernetes enabled), Docker Engine 29.5.2, host-side Docker Compose 5.8.1,
Go 1.27.5 (lint with `GOTOOLCHAIN=go1.25.0`). A disposable `postgres:17-alpine`
on `127.0.0.1:55432` (the existing `optimus-dev` database was not touched) was
migrated to version 22 and seeded; the server ran from a local build on :18080.
The SSH Docker host and Git server was one `docker:27-cli` container (Compose
plugin v2.33.0, OpenSSH, Git) on `127.0.0.1:2222` with the VM's Docker socket and
`/opt/optimus/compose` bind-mounted; `deploy` user in the socket group, `git`
user with `git-shell`, bare repo `ssh://git@127.0.0.1:2222/srv/git/apps.git`.
One freshly generated ed25519 key was registered once as an SSH key credential
and used for both the host and the repository.

| Step | Result |
| --- | --- |
| Host probe/create/test | Fingerprint confirmed from probe and pinned; test `ok: true`, server 29.5.2 / API 1.54 |
| Repo probe/create/test | SSH key auth, host key pinned, branches `[main]`, compose dirs `[apps/web]` |
| App create + PUT env | `not_deployed`; env response returns keys and revision only |
| Deploy 1 (`up`, `2a51ea6`) | `succeeded`; status `synced`; `web` runs `nginx:1.27-alpine`; volume `smoke-web_cache`; manifest `[compose.yaml]` |
| `.env` on host | mode `600`, owner `deploy`; variable reaches the container |
| Image-tag commit `814c8b4` | status `out_of_sync`, reasons `[new_commit]`; after an env change `[new_commit, env_changed]` |
| Deploy 2 (`up`) | `succeeded`; `synced`; `nginx:1.27.3-alpine` running; `data/keep.txt` survived |
| Down (no volumes) | `runtime_state: stopped`, status `stopped`, 0 containers, volume still present |
| Down `remove_volumes` without/with wrong `confirm_project` | `40002 docker.compose.confirm_project_required` (both) |
| Down `remove_volumes` + `confirm_project` | volume removed; `.env`, `compose.yaml`, `data/keep.txt` kept |
| Up, then DELETE teardown + remove volumes | `leftover_note: true`; containers, network and volume gone; only `data/keep.txt` left; app GET 40401 |
| Secret checks | env values absent from deployment output, server log, audit rows and a full `pg_dump` (0 matches) |
| Audit | `docker.compose_app.create/env/delete`, `docker.compose.deploy.up/down`, `docker.compose.down_volumes`; env audits list key names only |
| Cleanup | repo, host and key deleted via API; smoke containers (`docker rm -f -v`), network, VM `/opt/optimus`, pulled smoke images and `tmp/` work files removed; no leftovers |

Observations (no product bug found):

- Alpine's `sshd_config` ships `AllowTcpForwarding no`; with it the host test
  reports "Docker socket unavailable on host" because Engine access uses SSH
  Unix-socket forwarding. Setting `yes` fixed it. This is a pre-existing Docker
  host prerequisite that `docs/operations/docker.md` does not mention.
- Delivered manifest files and `.env` carry a 1970-01-01 mtime (tar headers
  without timestamps); cosmetic.
- An empty `<root>/.staging` directory remains after successful deployments;
  per-deployment staging directories are removed as designed.

Gate (2026-12-15, working tree, all exit 0):

- `GOTOOLCHAIN=go1.25.0 make lint` — PASS (no findings).
- `make test` — PASS (58 packages ok; Makefile target reuses Go's test cache).
- `DOCKER_HOST=unix://<colima socket> make test-int` — PASS (75 packages ok,
  `-count=1`, including all `internal/modules/docker/...` packages).
- `make swagger-diff`, `make perm-check` — PASS (no diff).
- `web/`: `bun run lint`, `typecheck`, `i18n:check` (keys OK), `test`
  (77 files / 416 tests passed), `build` — PASS; `web/dist/.gitkeep` retained.

Final-review residuals (fixed 2026-12-15 after operator authorization):

- A stream that fills the capture limit drops its last (longest secret − 1)
  bytes before redaction, so a secret split by the cut is never persisted.
- `deployed_repo_id/branch/path` are written only with a successful up
  (paired with `last_deployed_sha`); a delivery that later fails sets only
  `ever_deployed`.
- `Redact` strips NUL before masking.
- Gates: docker unit tests (`-race`), `dbtest` for docker, credentials,
  migrations and `cmd`, and `make lint` — PASS.

Operator UI walkthrough (2026-12-15): Colima `optimus-dev` stack with an SSH
Docker host and Git server fixture container; Git repository, application,
deploy, out-of-sync after a new commit, redeploy, down with and without volume
removal, and delete were accepted. The fixture was removed afterwards.

Delivery (2026-12-15, operator-authorized): commit `e95722f` on
`feat/docker-compose-gitops`; PR #21 checks passed (backend quality, unit and
database tests, web checks, Docker build); merged to main as `558ce0b`. Main CI
run 49510280046 passed every gate and published `main-558ce0b` to GHCR and
Docker Hub.

Per-host compose directory (2026-12-15): the first Production deploy failed
because the SSH user could not create the fixed `/opt/optimus/compose`. The
design addendum replaced it with `docker_hosts.compose_root` in migration
00022, defaulting to `<SSH user home>/optimus-compose` and locked after
delivery, plus compose readiness checks in host probe/test and a named
upload error. This supersedes the `DefaultRoot` and `/opt/optimus/compose`
prerequisite in the tasks above. Gates: `GOTOOLCHAIN=go1.25.0 make lint`,
`make test`, `make test-int`, `make swagger-diff`, `make perm-check`, and the
web lint/typecheck/i18n/test (426)/build — PASS. A real-SSH run on Colima
covered detection of `/home/deploy/optimus-compose`, an unwritable root, an
invalid path (40002), pinning on test, the post-delivery lock (44002), a host
without a root, a permission-denied upload and teardown — PASS. Merged as PR
#23 (`9cdd90f`); main CI run 49587729092 published `main-9cdd90f`.

Production acceptance (2026-12-15): the operator upgraded Production to
`main-9cdd90f` and reported that Docker Compose GitOps meets the requirements.
Not released.
