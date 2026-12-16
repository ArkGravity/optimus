# Optimus Project Guide

## First Read

Read this file and the active design/plan before substantial changes. See
[docs/README.md](docs/README.md) for document ownership and
[docs/history.md](docs/history.md) for the mapping from historical paths. This is the sole project
operating-contract file. Keep code comments in English.
Unless the operator explicitly instructs otherwise, implement code changes on
a new branch or worktree; never edit code directly on main.
Use mem0 with `user_id = "logic"` and native `app_id = "optimus"`. Pass both
as top-level fields when writing; when searching or listing, include both in
`filters`, combined with AND. Do not duplicate project scope in metadata or add
project-name prefixes to memory text. Omit metadata by default; add only
essential information not already represented by native fields or memory text.
Cross-check checkpoints with Git status/history.

## Status

Latest release (2026-12-15): **v0.1.6**, Docker Compose GitOps (PR #21, #23,
#24; notes PR #26), published as
[GitHub Release `483905034`](https://github.com/ArkGravity/optimus/releases/tag/v0.1.6)
at `2026-12-15T21:32:40Z` from `ad71ab3`. Git repositories, compose
applications delivered to Docker hosts over SSH into each host's
`compose_root` (default `<SSH user home>/optimus-compose`, detected by Test
connection, locked after delivery), encrypted `.env`, deployments with drift
status, 24-hour UI timestamps (PR #19) and migration 00022. The operator
authorized publication and accepted the feature in Production at
`main-9cdd90f` (2026-12-15); the tagged revision itself has not been
Production-accepted. Design:
`docs/superpowers/specs/2026-12-14-docker-compose-gitops-design.md`; plan:
`docs/superpowers/plans/2026-12-14-docker-compose-gitops.md`; operations:
`docs/operations/docker.md`; checklist: `docs/testing/docker-compose.md`;
release evidence: `docs/releases/records/v0.1.6.md`.

Schema: head is `00022_create_docker_compose.sql` (published in v0.1.6); the
next migration is 00023.
Published migrations, version tags, images and release attachments are
immutable; publish a new version for corrections and never move a tag (the
2026-12-16 removal of v0.1.0–v0.1.4 was an explicit operator exception).
The published 00001–00022 migrations are the only supported schema lineage;
see `docs/operations/recovery.md`.

Environments: Dev and Production (UAT skipped). Production acceptance records:
P0–P4 at `d0016d0` (2026-10-28, historical schema), real AWS/Aliyun/GCP inventory
at `main-1bbb8fe` (2026-11-05), native GKE at `709db86` (2026-11-13), the
v0.1.4 revision before its publication, and Docker Compose GitOps at
`main-9cdd90f` (2026-12-15). Fixture and CI evidence never substitutes
for real-provider or operator acceptance; record them separately.
Observability Center is a single Coming Soon page.

| Version | Date | GitHub Release | Source commit | Annotated tag object |
| --- | --- | --- | --- | --- |
| v0.1.6 | 2026-12-15 | `483905034` | `ad71ab3e6e79356249db019a235df003877fcbed` | `742ee64648e1b49d3b9e2dcced0aa877878f789b` |
| v0.1.5 | 2026-12-10 | `477134350` | `46019609daad5dc31a5c6ac67bc2db37dbfab4ba` | `a909d26b562d8ba0233832bd78a5baf9cc77c3d5` |
| v0.1.4 | 2026-11-18 | `450662295` | `9fabf263003c525668fe1f4b11da46026ce0f571` | `50c0dfe94077fa40618c3299ac897f9e35a9f7c2` |
| v0.1.3 | 2026-11-18 | `450441441` | `29a966d63a05f17894b468f5ba4cd3ea0a6bcdc4` | `80b317f9cf96a770d044a19b348ca1f68af6bc13` |
| v0.1.2 | 2026-11-12 | `443492677` | `c610ee11de8ad3a889f784897d9eaa534ce22f2a` | `d6c9f82e01fb577960eae14f52e4e7bdb24deef9` |
| v0.1.1 | 2026-11-12 | `443447913` | `bdab35a1beef238f0738d66a100e54dbf6481b77` | `442c8100757b424364c5495820f13c2b00042c0c` |
| v0.1.0 | 2026-11-06 | `437039266` | `7102a3f60b84ce9dcf978596a49e3552ea907dc5` | `f8a132fa02ee97aa1733bb055ad0c8ccb8812eb8` |

Only v0.1.5 and v0.1.6 remain on GitHub. At the operator's request the
v0.1.0–v0.1.4 GitHub Releases, their attachments and their tags were deleted on
2026-12-16; their rows above are history only, their source commits remain on
main and their versioned images remain in GHCR and Docker Hub (v0.1.1 never had
attachments or images). Do not recreate those tags or releases. Each remaining
release has six verified attachments and identical amd64/arm64 images in GHCR
and Docker Hub. The release workflow's publisher has repeatedly failed its
immediate draft read-back on attempt 1; rerunning reuses the tested outputs and
replaces nothing. Each `docs/releases/records/vX.Y.Z.md` holds the exact CI
runs, image index digests and verification evidence.

Design and implementation history (P0–P4, monorepo merge, multi-cloud assets,
container navigation, GKE, Docker, UI refresh) lives in `docs/superpowers/specs`
and `docs/superpowers/plans`. Read the relevant design and plan before changing
that area. Do not commit, push, release or deploy without explicit operator
authorization for that specific change.

## Repository Layout

- Repository root: Go module `github.com/ArkGravity/optimus` — `cmd/optimus`
  (single binary), `cmd/dump-permissions` (dev tool), `internal/`,
  `migrations/`, `configs/`, `api/docs/`, `tests/`.
- `web/`: Vue 3 SPA built with Bun and Vite. `web/embed.go` embeds `web/dist`.
- `docs/`: generated API spec and permission catalog, UI notes, release
  notes and records (`releases/`), manual smoke checklists (`testing/`), and
  `superpowers/specs|plans`.
- `scripts/`: CI change classifier and release tooling;
  `web/scripts/`: i18n key parity checker.

## Commands

Run from the repository root:

- `make help`
- `make deps` (frontend lockfile install, `go mod download`, pinned goose/swag/golangci-lint)
- `make run` (`go run`, API on :8080) and `make web-dev` (Vite on :5173)
- `make build` (web build, then `bin/optimus` with the UI embedded)
- `make test` / `make test-int`
- `make lint`
- `make web-install` / `make web` / `make web-check`
- `make swag` / `make swagger-diff`
- `make dump-perms` / `make perm-check`
- `make migrate-up` / `make migrate-down`
- `make migrate-new name=<snake_case>` (sequential numbering, next is 00023)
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
- Use Colima's built-in Kubernetes for routine P2/P3 local development and
  application smoke tests. Use the `colima` kube context and a disposable
  namespace; never stop or delete the shared cluster during teardown.
- Linux/WSL2 without `/dev/kvm` may use slower QEMU software virtualization.
  This local-runtime policy does not apply to CI runners.
- Keep Go `TMPDIR`, `GOCACHE`, and `GOLANGCI_LINT_CACHE` under the ignored
  `tmp/` tree. The Makefile owns these defaults. Do not place build caches under
  `/tmp`, which may be a size-limited tmpfs.

## Non-Negotiable Invariants

- Keep `go.mod` at `go 1.25` with `ignore ./web/node_modules`.
- Keep `k8s.io/client-go` and `k8s.io/apimachinery` pinned to `v0.30.14`.
- Keep `helm.sh/helm/v3` pinned to `v3.15.4` unless the compatibility story is
  reopened deliberately.
- Add permissions only in `internal/infra/permissions/codes.go`, then
  run `make dump-perms` and `make perm-check`.
- Regenerate Swagger with `make swag` after handler annotation or API contract
  changes, then run `make swagger-diff`.
- Keep client-facing backend errors inside the envelope and use `apperr.New` or
  `apperr.Wrap`; do not leak raw error text to clients.
- Keep zh-CN/en-US locale parity and Linux-compatible (lowercase/kebab-case)
  frontend paths.
- Keep `web/dist/.gitkeep` tracked; `bun run build` recreates it after Vite
  empties `dist/`.
- Keep code comments in English.
- Docker Compose: send remote host commands only through the
  `internal/modules/docker/compose` constructors. Deliver under the host's
  `compose_root` (default `<SSH user home>/optimus-compose`), never a fixed
  path, and keep it immutable once an application may have files there. Never
  delete the managed compose directory recursively; remove only manifest files
  and `.env`.
- Pin SSH host keys trust-on-first-use for Docker hosts and Git SSH
  repositories: pin after every successful contact while unset, fail on
  mismatch (44106), and clear only through Re-trust.
- Accept only `https` and `ssh` Git URLs without embedded credentials.

## Backend Architecture

- Module layering is `dto.go` -> `repo.go` -> `service.go` -> `handler.go`.
  Handlers bind and validate input, services own business logic and audit/cache
  effects, repositories own GORM access, and business JSON handlers return the
  fixed `{code,data,message,message_key?}` envelope. `GET /api/v1/health`
  returns a raw `{db,version}` probe; pod logs use SSE.
- `cmd/optimus/server.go` is the only composition root. It loads configuration,
  registers all in-code permissions, creates the shared RBAC cache and audit
  recorder, wires credential consumers, and mounts routes. `cmd/optimus/main.go`
  only dispatches subcommands (`server` is the default).
- Every mutating service path records through that shared audit recorder; do
  not construct a second recorder.
- Mount protected routes through nested `Group("", middleware)` groups. Passing
  permission middleware as variadic `GET`/`POST` arguments is not equivalent
  when handlers are registered separately.
- Permission resolution joins permissions, roles, and users while excluding
  soft-deleted users and roles. Services that change roles, user roles, or role
  permissions must invalidate the appropriate shared permission cache.
- Access tokens expire after 15 minutes and refresh tokens after 168 hours.
  Refresh tokens are persisted and rotated; replay is rejected. Login is
  rate-limited per IP.
- P3 Helm mutations and application deletion share the transaction-scoped
  application advisory lock. Keep the installed-release deletion check inside
  that lock.
- Goose migrations live in `migrations/` and are embedded; `optimus migrate`
  and `make migrate-*` use the same files. Models live in `internal/models/`;
  database integration tests use dockertest and `dbtest`.

## Web UI Serving

- `internal/infra/webui` is the Gin `NoRoute` handler, so API routes always
  win. Unknown `/api*` and `/swagger*` paths return the JSON envelope (40401),
  never the SPA shell. Only GET/HEAD are served.
- Hashed `/assets/*` are immutable; `index.html` is `no-store`; other files
  revalidate. Known Assets menu pages and legal detail URLs under `/assets/`
  fall back to the `no-store` index shell. Missing built/hashed/dotted resources
  and unknown paths under that prefix return 404; other misses fall back to
  `index.html`.
- The embedded build is preloaded at startup with ETags and gzip variants.
  `server.web_dir` serves a build from disk per request instead.
- `middleware.SecurityHeaders` applies nosniff, `X-Frame-Options: SAMEORIGIN`
  and `Referrer-Policy` to every response.
- `server.trusted_proxies` is empty by default, so `X-Forwarded-For` is ignored
  and `c.ClientIP()` is the TCP peer. Set it to the TLS proxy's IP/CIDR when
  fronted by a proxy; never trust all proxies.

## Frontend Architecture

- Bootstrap order is Pinia, Ant Design Vue, i18n, API client, provided module
  APIs, router guards, then mount.
- Static routes contain login/error/profile pages and application and asset
  detail/action sub-routes. On the first authenticated navigation,
  fetch `/me`, menus, and permissions in parallel, register dynamic routes,
  then replace-navigate to the original destination.
- Permission enforcement has two synchronized layers: route
  `meta.permission` and the `v-permission` directive. Both read the Pinia auth
  permission state; components must not re-fetch permissions.
- The API client validates the fixed envelope and converts nonzero codes to
  `BizError`. Concurrent HTTP and SSE 401 responses share the store's
  single-flight refresh promise; each original request is replayed at most once.
- Locale files are `web/src/locales/zh-CN.json` and `web/src/locales/en-US.json`;
  `bun run i18n:check` enforces parity. The Vite alias `@/*` maps to `src/*` and
  the dev `/api/v1` proxy targets `http://localhost:8080`.
- Custom surfaces use Ant Design theme tokens via `AppTheme`. The jade brand
  palette lives in `web/src/theme/brand.ts`; light mode pins hand-tuned primary
  and info tints. Theme preference is light/dark/system (`app.resolvedTheme` is
  the effective one); theme and language are switched from the sidebar account
  menu, not the header.
- The header shows section tabs from `useSectionNav` (Inventory, Kubernetes,
  Docker) or the current menu name, plus version, Docs and Submit issue. Section
  pages render no in-page navigation. List cards carry no page title; create
  actions sit in the filter row and resource-type switches sit above the
  toolbar. Only non-Clusters Kubernetes sections show `ClusterPicker`.
  English menu group names are short (Assets, Containers, Applications, ...);
  Chinese names are unchanged. Menu names are locale keys, so renames need no
  reseed.
  `web/public/optimus-logo.svg` is shared by the sidebar, login and favicon
  with a PNG export for the README (see `docs/branding.md`). See `docs/workspace-tabs.md` before extending
  page state retention: only approved filter/pagination/scroll state
  is retained in memory; streams, polling and sensitive content are never cached.

## UI and API Contracts

- All application requests use `/api/v1/*` and the fixed backend envelope.
  API, menu and permission changes land in the same change as the UI that uses
  them.
- `web/src/test/fixtures/menu-contract.json` is the reviewed snapshot of
  `internal/seed` menus. Update it with backend menu changes and run the
  route/casing tests; it is test data, not the runtime menu source.
- Use `ClusterPicker` and the Kubernetes store for cluster selection, inside
  Kubernetes pages only. An absent selection shows a prompt; never auto-select
  or redirect.
- Pod logs use SSE and `http.ResponseController(c.Writer).Flush()`. The
  frontend consumes streams with `fetch` and `ReadableStream`, not
  `EventSource`, so the JWT stays in the Authorization header. Logout resets
  active streams.

## Credentials and Kubernetes Architecture

- The P1 vault uses AES-256-GCM. Load `OPTIMUS_VAULT_MASTER_KEY` or
  `OPTIMUS_VAULT_MASTER_KEY_FILE` before opening the database so a missing key
  fails fast.
- `credentials.Consumer` is the sole downstream Go API for credentials. Never
  bypass it with HTTP or a second cipher. Use `credentials.WithActor` for
  non-HTTP actors. Kubeconfigs reject `exec` and `auth-provider` plugins.
- Active clusters require a kubeconfig reference. Credential deletion locks
  that credential, refuses live references, detaches only deleted-cluster
  references, and physically deletes the credential with its audit event in
  one transaction. Keep the restrictive FK and live-row check constraint.
- P2 Kubernetes endpoints are read-only: do not add exec, apply, write verbs,
  or watch without reopening the P2 design. Build and discard a fresh client
  per request. Normalize API-server failures through `k8s/apierr`.
- The secret `/data` reveal endpoint is the only path that returns plaintext
  Kubernetes secret values and remains gated by `k8s:secret:reveal`.

## Generated Artifacts and Dependency Pins

- `make swag` updates both `api/docs/swagger.json` and
  `docs/api/swagger.json`; run `make swagger-diff` after regeneration.
- Permission codes originate only in `internal/infra/permissions/codes.go`, are
  registered into the DB at startup, gate backend routes and frontend controls,
  and generate `docs/permissions.md` through `make dump-perms`.
- The AWS SDK Go v2 modules and `github.com/robfig/cron/v3` must remain versions
  compatible with Go 1.25. Pin an offending transitive module instead of
  raising the Go directive.
- CORS environment values are comma-separated, not JSON arrays, for example
  `OPTIMUS_CORS_ALLOWED_ORIGINS=https://a.example.com,https://b.example.com`.
  The embedded UI is same-origin and needs no CORS entry.

## P4 Assets Rules

For P4, preserve the historical AWS baseline in
`docs/superpowers/plans/2026-06-11-p4-assets.md`; active multi-cloud work follows
`docs/superpowers/plans/2026-10-28-multicloud-assets.md`.
The most important rules are:

- `credentials.Consumer` is the only path for cloud keys.
- Fetch cloud keys with a purpose like `assets.sync.<reason>` and wipe them
  after use.
- Build provider clients per unit/request using explicit selected credentials; do
  not cache SDK clients or use ambient authentication.
- Only authoritative successful full sweeps may soft-delete missing resources.
- VPC and subnet sweeps are one transaction and one `network` sync-run unit.
- Manual sync is asynchronous: the handler returns immediately and the worker
  owns the account lock.
- Cron writes `assets_sync_runs`; it does not write audit rows.
- Cloud-key delete must remain nil-safe when the P4 assets in-use counter is not
  wired. When wired, deleting a referenced cloud key fails with code `43001`.
- Cloud-key deletion locks the credential, refuses live cloud-account
  references (including disabled accounts), and detaches only deleted-account
  references in the same transaction as physical deletion and the shared audit
  event. Keep the foreign key and live-account reference check constraint.
- Removing regions from a cloud account must explicitly soft-delete resources in
  those removed regions.
- P4 frontend paths must be lowercase/kebab-case to match Linux production.
- `assets.Consumer` is the non-HTTP lookup seam for downstream phases and
  returns `ErrAssetsInstanceNotFound` for absent matches.
- P4 runtime configuration uses `OPTIMUS_ASSETS_SYNC_CRON`,
  `OPTIMUS_ASSETS_SYNC_STARTUP_DELAY`,
  `OPTIMUS_ASSETS_SYNC_RUN_RETENTION_DAYS`,
  `OPTIMUS_ASSETS_REQUEST_TIMEOUT` (Aliyun/GCP, 30s),
  `OPTIMUS_ASSETS_AWS_REQUEST_TIMEOUT` (independent AWS override, 30s) and
  `OPTIMUS_ASSETS_SYNC_TIMEOUT` (account ceiling, 15m). Positive configured account
  ceilings above 15m remain effective; unit budgets remain at most 15m and actual
  global/regional/zonal plans determine the overflow-safe aggregate budget.

The manual inventory checklist (all providers) is `docs/testing/inventory.md`.
Real AWS/Aliyun/GCP inventory was accepted at `main-1bbb8fe`; fixtures are
separate evidence. Do not add cloud write/manage APIs.
GCP uses fixed official universe/endpoints. Ambient mTLS discovery is unsupported:
`GOOGLE_API_USE_CLIENT_CERTIFICATE` accepts unset/case-insensitive false only;
true/unknown fails Config before SDK discovery. Never mutate global environment
variables or log raw SDK payloads, SA JSON, JWTs or AK/SK.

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
- Container health checks use GET; keep `/api/v1/health` registered for GET.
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

## Repository and Delivery

- GitHub: https://github.com/ArkGravity/optimus
- `Dockerfile` builds `web/` with Bun and the single `optimus` binary with the
  UI embedded. `docker-compose.yml` and `.env.example` own the deployment stack:
  `postgres`, one-shot `migrate` and `seed`, and `optimus`, all from one image
  versioned by `OPTIMUS_VERSION`.
- `.github/workflows/ci.yml` runs web, backend quality, unit, database and
  Docker build gates; only main publishes to `ghcr.io/arkgravity/optimus` and
  `docker.io/logic3579/optimus`, tagged `main-<short-sha>`, after every gate
  passes. Both Docker jobs build linux/amd64 and linux/arm64. Keep QEMU setup
  before Buildx; compile Go on BUILDPLATFORM with TARGETOS/TARGETARCH and
  CGO_ENABLED=0. CI uses one disposable PostgreSQL 17 instance via
  `OPTIMUS_TEST_POSTGRES_DSN`, with a separate migrated database per test.
  Never point this variable at an application server. Local tests default to
  dockertest. Keep `-race -count=1`. Cache `tmp/go-cache` per job. Prose-only
  changes skip database and image work; manual dispatch and unknown history run
  full checks. See README for details and registry setup.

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
