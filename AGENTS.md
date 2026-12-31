# Optimus Project Guide

## First Read

This is the sole project operating-contract file. Before substantial changes,
read it and the relevant [architecture](docs/architecture/README.md) document,
which describes current behaviour, invariants and design decisions per area
(platform, credentials, Kubernetes, Helm applications, inventory, Docker).
[docs/README.md](docs/README.md) indexes all documentation;
[docs/history.md](docs/history.md) holds releases, acceptance records and
mappings for historical paths.

- Unless the operator explicitly instructs otherwise, implement changes on a
  new branch or worktree; never edit code directly on main.
- Do not commit, push, release or deploy without explicit operator
  authorization for that specific change.
- Keep code comments in English.
- New work uses a spec and plan in `docs/superpowers/`. After merge, fold the
  lasting decisions into the matching architecture document and delete the
  spec and plan. Update architecture documents in the same change as the
  behaviour they describe.
- Use mem0 with `user_id = "logic"` and native `app_id = "optimus"`. Pass both
  as top-level fields when writing; when searching or listing, include both in
  `filters`, combined with AND. Do not duplicate project scope in metadata or
  add project-name prefixes to memory text. Omit metadata by default. Cross-check
  checkpoints with Git status/history.

## Status

- Latest release: **v0.1.6** (2026-12-23), Git repositories under Credentials
  and Docker Compose GitOps; evidence in `docs/releases/records/v0.1.6.md`.
  Only v0.1.5 and v0.1.6 remain on GitHub; see
  [history](docs/history.md#releases) before touching releases or tags.
- Schema head: `00030_prepare_edge_rounds.sql`; the next migration is
  00031. The published 00001–00023 migrations are the only supported lineage;
  00024–00030 (user groups, asset data policies, tag evidence, sync units and
  rounds, asset change records, asset relation references, edge-round
  preparation) are unreleased.
- Environments: Dev and Production (UAT skipped). Production is being
  installed fresh from v0.1.6 by the operator. Earlier acceptance records are in
  [history](docs/history.md#acceptance-records).
  Fixture and CI evidence never substitutes for real-provider or operator
  acceptance; record them separately.
- Published migrations, version tags, images and release attachments are
  immutable; publish a new version for corrections and never move a tag. The
  2026-12-16 removal of v0.1.0–v0.1.4 was an explicit operator exception.

## Repository Layout

- Repository root: Go module `github.com/ArkGravity/optimus` — `cmd/optimus`
  (single binary), `cmd/dump-permissions` (dev tool), `internal/`,
  `migrations/`, `configs/`, `api/docs/`, `tests/`.
- `web/`: Vue 3 SPA built with Bun and Vite. `web/embed.go` embeds `web/dist`.
  The Vite alias `@/*` maps to `src/*`; the dev `/api/v1` proxy targets
  `http://localhost:8080`.
- `docs/`: architecture (`architecture/`), operations and installation guides,
  release notes and records (`releases/`), manual smoke checklists
  (`testing/`), generated API spec and permission catalog, in-progress work
  (`superpowers/`).
- `scripts/`: CI change classifier and release tooling;
  `web/scripts/`: i18n key parity checker.

## Commands

Run from the repository root:

- `make help`
- `make deps` (frontend lockfile install, `go mod download`, pinned goose/swag/golangci-lint)
- `make run` (`go run`, API on :8080) and `make web-dev` (Vite on :5173)
- `make build` (web build, then `bin/optimus` with the UI embedded)
- `make test` / `make test-int` / `make test-release`
- `make lint`
- `make web-install` / `make web` / `make web-check`
- `make swag` / `make swagger-diff`
- `make dump-perms` / `make perm-check`
- `make migrate-up` / `make migrate-down`
- `make migrate-new name=<snake_case>` (sequential numbering, next is 00031)
- `make seed`

Frontend commands run from `web/`: `bun install`, `bun run dev`,
`bun run lint`, `bun run typecheck`, `bun run i18n:check`, `bun run test`,
`bun run test:watch`, `bun run build`. Use `bun` only for web dependency work;
do not use npm, pnpm, or yarn.

Focused tests: `go test ./internal/modules/user/... -run TestService_Create -race`
and, from `web/`, `bun x vitest run path/to/file.test.ts -t "name pattern"`.
Integration variants require Colima Docker and the `dbtest` build tag.
`OPTIMUS_JWT_SECRET` must be at least 32 bytes or the server refuses to start.

## Local Runtime Policy

- Use Colima for project-local Docker and Kubernetes on both macOS and Linux.
- Start the default profile with
  `colima start --runtime docker --kubernetes`, then select the `colima` Docker
  and kube contexts.
- Verify readiness with `colima status`, `docker info`, and
  `kubectl cluster-info` before Docker-backed integration or smoke tests.
- Run Docker Compose, dockertest, `make test-int`, and smoke containers on Colima's
  Docker runtime. Do not silently use Docker Desktop or a host system Docker
  daemon instead.
- Run the full stack with `docker compose up -d --build`; it builds the single
  image from this repository. Published-image deployments use `pull` followed by
  `up -d --no-build` and need no source checkout. Start only `postgres` when
  running the server and Vite on the host. Connect with `psql` through the
  loopback-only PostgreSQL port; no Adminer service is maintained.
- Invoke Docker Compose exclusively through the Docker CLI as
  `docker compose ...`. The Homebrew Compose plugin is exposed through
  `~/.docker/cli-plugins/docker-compose`; verify it with
  `docker compose version` before local development or smoke tests.
- For tools that ignore Docker contexts, use the socket reported by
  `colima status` through `DOCKER_HOST`; never hardcode a macOS `/Users/...`
  path or assume `/var/run/docker.sock`.
- Use Colima's built-in Kubernetes for routine Kubernetes and Helm development
  and smoke tests. Use the `colima` kube context and a disposable namespace;
  never stop or delete the shared cluster during teardown.
- Linux/WSL2 without `/dev/kvm` may use slower QEMU software virtualization.
  This local-runtime policy does not apply to CI runners.
- Keep Go `TMPDIR`, `GOCACHE`, and `GOLANGCI_LINT_CACHE` under the ignored
  `tmp/` tree. The Makefile owns these defaults. Do not place build caches under
  `/tmp`, which may be a size-limited tmpfs.

## Non-Negotiable Invariants

Details and rationale are in the architecture documents named in brackets.

Toolchain and generated artifacts:

- Keep `go.mod` at `go 1.25` with `ignore ./web/node_modules`. Keep
  `k8s.io/client-go` and `k8s.io/apimachinery` at `v0.30.14` and
  `helm.sh/helm/v3` at `v3.15.4`. The AWS SDK Go v2 modules and
  `github.com/robfig/cron/v3` must stay Go 1.25-compatible; pin an offending
  transitive module instead of raising the Go directive.
- Add permissions only in `internal/infra/permissions/codes.go`, then run
  `make dump-perms` and `make perm-check`.
- After handler annotation or API contract changes, run `make swag` (updates
  `api/docs/` and `docs/api/swagger.json`) and `make swagger-diff`.
- Keep `web/dist/.gitkeep` tracked; `bun run build` recreates it.
- Migrations are append-only; never edit a published one.

Backend [platform]:

- Layer modules `dto.go` → `repo.go` → `service.go` → `handler.go`.
  `cmd/optimus/server.go` is the only composition root; `cmd/optimus/main.go`
  only dispatches subcommands.
- Business JSON uses the `{code,data,message,message_key?}` envelope; create
  errors with `apperr.New`/`apperr.Wrap` and never leak raw error text.
  Keep `GET /api/v1/health` (raw `{db,version}`) for container health checks.
- Every mutating service path records through the one shared audit recorder.
- Mount protected routes through nested `Group("", RequirePermission(...))`
  groups, not variadic route middleware. Services that change roles, user
  roles, role permissions or user status invalidate the shared permission
  cache; protected routes keep `RequireActiveUser` after JWT authentication.
- `server.trusted_proxies` stays empty unless fronted by a TLS proxy; never
  trust all proxies. CORS environment values are comma-separated.

Frontend [platform]:

- Keep zh-CN/en-US locale parity and lowercase kebab-case paths.
- Enforce permissions through route `meta.permission` and `v-permission`, both
  reading the auth store; components never re-fetch permissions.
- API, menu and permission changes land in the same change as the UI that uses
  them. Update `web/src/test/fixtures/menu-contract.json` with seed menu
  changes.
- Streams use `fetch` + `ReadableStream`, never `EventSource`. Only approved
  list state is retained across navigation (`docs/workspace-tabs.md`).
- Use Ant Design tokens via `AppTheme`; follow the list-page layout in the
  platform document.

Credentials [credentials]:

- `credentials.Consumer` is the only way to read decrypted material; never
  bypass it with HTTP or a second cipher. Pass a purpose, use
  `credentials.WithActor` for non-HTTP work, build clients per operation, wipe
  material afterwards and never use ambient credentials.
- Load the vault key before opening the database. Kubeconfigs reject `exec`
  and `auth-provider` plugins.
- Credential deletion locks the credential, refuses live references, detaches
  only deleted references and deletes with its audit event in one
  transaction. Keep the restrictive foreign keys and check constraints.
- Git repositories are credentials. Consumers reach them only through the
  `credentials/gitrepo` access service (`Meta`, `Remote`, `Checkout`), which
  owns auth, consumption audit, host-key pinning and wiping; Credentials never
  imports a consumer module. Accept only `https` and `ssh` Git URLs without
  embedded credentials. Git errors use `45xxx`.

Kubernetes and Helm [kubernetes, applications]:

- Kubernetes endpoints are read-only: no exec, apply, write verbs or watches
  without a new design. Build a fresh client per request and normalize
  failures through `k8s/apierr`. Only `/secrets/:ns/:name/data`
  (`k8s:secret:reveal`) returns plaintext secret values.
- `ClusterPicker` is used inside Kubernetes pages only; never auto-select.
- Helm mutations and application deletion share the per-application advisory
  lock; keep the installed-release check inside it.

Inventory [inventory]:

- No cloud write or manage APIs. Only authoritative, successful full sweeps
  soft-delete missing resources; removing a region soft-deletes its resources.
- Every asset read (lists, counts, details, nested reads, accounts, sync runs,
  `assets.Consumer`) takes a required `scope.Grants`; the zero value denies
  and only background work uses `scope.System()`. Grants are evaluated one at
  a time, never merged; account actions never imply data read. Soft-deleted
  accounts and their rows are hidden for everyone. Audit logs, cloud-key
  in-use checks and account name uniqueness are the only documented
  exceptions.
- Manual sync returns immediately; the worker owns the account lock. Cron
  writes sync runs, not audit rows.
- Cloud-key deletion refuses live (including disabled) account references with
  `43001` and stays nil-safe when the in-use counter is not wired.
- GCP uses fixed official endpoints; `GOOGLE_API_USE_CLIENT_CERTIFICATE` must
  be unset or false. Never log raw SDK payloads, SA JSON, JWTs or AK/SK, and
  never mutate process environment variables.

Docker [docker]:

- Send remote host commands only through the
  `internal/modules/docker/compose` constructors. Deliver under the host's
  `compose_root`, never a fixed path, and keep it immutable once an
  application may have files there. Never delete the managed compose directory
  recursively; remove only manifest files and `.env`.
- Pin SSH host keys trust-on-first-use for Docker hosts and Credentials Git
  SSH repositories: pin while unset, fail on mismatch (44106), clear only
  through Re-trust.

## Local Gotchas

- Remote Linux Docker bridge MTU can hang package downloads during image builds;
  see `docs/operations/troubleshooting.md`.
- The image build runs the Vite build and a large Go build. On 2026-09-24 a
  2 GiB Colima VM (with k3s) ran out of memory during the Vite stage; the OOM
  killer also broke Colima's Docker socket forward. 4 CPU / 8 GiB builds fine.
- New CI image tags include linux/amd64 and linux/arm64; Docker selects the
  daemon's architecture automatically. Older amd64-only tags still require
  emulation on arm64 hosts or a local build. Provenance entries marked
  unknown/unknown are metadata, not additional runnable architectures.
- Colima's k3s API listens on the VM port shown in the `colima` kubeconfig
  (not 6443). Containers reach it via their network gateway IP with
  `tls-server-name: kubernetes`.
- `golangci-lint` v1.64.8 cannot read Go 1.27+ export data. When the local Go
  is newer than CI's 1.25, run `GOTOOLCHAIN=go1.25.0 make lint`.
- Node 25+ defines a global `localStorage` that shadows jsdom's in Vitest;
  tests that need storage install `web/src/test/memory-storage.ts`.
- The initial administrator password is printed exactly once by seed. If it is
  lost, reset it through the database.
- Generate the vault key with `go run ./cmd/optimus vault-keygen`, store it
  securely, and never rotate it casually; an absent or incorrect key prevents
  startup or credential decryption.
- A PostgreSQL named volume retains its original database password even if
  `.env` changes. Never use `docker compose down -v` as a password-rotation
  technique on persistent environments because it erases all data.
- Development volumes initialized by PostgreSQL 16 cannot start under 17;
  recreate disposable dev volumes.
- Use multi-character namespaces in YAML round-trip tests; a one-character
  namespace can be decoded unexpectedly by `sigs.k8s.io/yaml`.
- The release smoke asserts the fresh-install table count and Goose head
  (`scripts/release/smoke.py`); update it with every migration that adds
  tables.

## Repository and Delivery

- GitHub: https://github.com/ArkGravity/optimus
- `Dockerfile` builds `web/` with Bun and the single `optimus` binary with the
  UI embedded. `docker-compose.yml` and `.env.example` own the deployment stack:
  `postgres`, one-shot `migrate` and `seed`, and `optimus`, all from one image
  versioned by `OPTIMUS_VERSION`.
- `.github/workflows/ci.yml` runs web, backend quality, unit, database and
  Docker build gates and publishes nothing; images reach
  `ghcr.io/arkgravity/optimus` and `docker.io/logic3579/optimus` only through
  the release workflow, tagged `vX.Y.Z`. The CI Docker build and the release
  build target linux/amd64 and linux/arm64. Keep QEMU setup
  before Buildx; compile Go on BUILDPLATFORM with TARGETOS/TARGETARCH and
  CGO_ENABLED=0. CI uses one disposable PostgreSQL 17 instance via
  `OPTIMUS_TEST_POSTGRES_DSN`, with a separate migrated database per test.
  Never point this variable at an application server. Local tests default to
  dockertest. Keep `-race -count=1`. Cache `tmp/go-cache` per job. Prose-only
  changes skip database and image work; manual dispatch and unknown history run
  full checks. Release validation requires the `Database tests` and
  `Build dual-platform image` steps to have run; keep those step names. See
  `docs/development/ci.md`.
- Releases follow `docs/development/releases.md`: a release-preparation PR
  with `docs/releases/vX.Y.Z.md`, an annotated tag on the exact main revision,
  the release workflow, draft review, then publication and a release record in
  `docs/releases/records/`.

## Agent Environment

`.codex/config.toml` configures mem0 over HTTP and enables the Context7,
superpowers and build-web-apps plugins. The Context7 plugin is disabled in the
global Codex configuration and enabled for this repository. Authenticate it
through the plugin's OAuth flow, then start a new Codex thread; do not add a
duplicate `[mcp_servers.context7]` entry.

Claude Code uses project-scoped equivalents: `.mcp.json` defines mem0 over HTTP
with `Authorization: Bearer ${MEM0_API_KEY}`, and `.claude/settings.json`
approves that server, allows its tools and enables the Context7, superpowers and
frontend-design plugins from `claude-plugins-official` (frontend-design replaces
build-web-apps). Context7 comes only from the plugin; do not add it to
`.mcp.json`. Keep personal overrides in the ignored
`.claude/settings.local.json`.

Export `MEM0_API_KEY` before starting either agent, and start it from the
repository root. Preserve the mem0 scope from First Read; before updating a
memory by ID, verify its user and application scope. Keep metadata minimal and
verify the saved text, scope and metadata after updates. Update this file and
the current checkpoint after milestones. Local `.omo/`, `.worktrees/` and agent
caches are ignored.
