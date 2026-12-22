# Changelog

## v0.1.6 — Unreleased

Docker Compose GitOps with Git repositories as shared credentials; additive
migrations 00022 and 00023. See [v0.1.6 notes](docs/releases/v0.1.6.md).

- Add Git repositories under Credentials > Git Repositories: HTTPS (public or
  token) and SSH-key repositories with SSH host-key pinning on first use and
  Re-trust. Features reference a repository by ID and reach it only through
  the Credentials Git access service, which owns authentication, consumption
  audit, host-key pinning and wiping. New permissions
  `credentials:git_repo:read|write|delete|use`; deletion is refused while live
  applications use a repository (`45001`), and an SSH key used by a repository
  cannot be deleted (`45002`).
- Add Docker Compose GitOps under Docker > Compose: bind a repository
  directory and branch to a Docker host and project, and deploy with
  `docker compose` over SSH (up, pull, down with a typed confirmation for
  volume removal). New permissions `docker:compose:read|write|deploy`.
  Checklist: [docs/testing/docker-compose.md](docs/testing/docker-compose.md).
- Store application `.env` values encrypted; only key names are returned and
  audited, and the delivered `.env` is written with mode 0600.
- Show live status (`synced`, `out_of_sync` with reasons, `stopped`), deployment
  history with redacted output, and teardown or detach deletion that keeps
  bind-mount data.
- Give each Docker host its own compose directory, defaulting to
  `<SSH user home>/optimus-compose` so no `sudo` is needed; Test connection
  checks it is writable and that `docker compose` runs, and fills it in. The
  directory is locked once applications have been delivered there. Delivered
  compose files carry their commit's time.
- Show absolute UI timestamps on a 24-hour clock.
- CI no longer publishes `main-<short-sha>` images; GHCR and Docker Hub
  receive images only from the release workflow. Release validation requires
  the database tests and image build to have run on the tagged commit.

## v0.1.5 — 2026-12-10

Console UI refresh; no backend, API or migration changes.

- Add the jade brand theme, a new logo and the infrastructure-map dashboard.
- Move Inventory, Kubernetes and Docker sections into header tabs; switch theme
  (Light / Dark / System, default System) and language from the account menu.
- Tighten list pages and shorten English menu group names. See
  [v0.1.5 notes](docs/releases/v0.1.5.md).

## Removed releases (v0.1.0–v0.1.4)

The GitHub Releases, attachments and tags for v0.1.0–v0.1.4 were removed on
2026-12-16 at the operator's request. The entries below are kept as
history (their notes were removed with them); their versioned images remain in
Docker Hub. Use v0.1.5 or later.

## v0.1.4 — 2026-11-18

Published with verified Linux amd64/arm64 archives and images in both registries
after Production acceptance of the Docker and Inventory UX revision.

- Add Docker hosts over SSH with image and container Engine operations, probe
  before save, and additive migration 00021.
- Align Inventory UX: Provider-first Cloud Accounts, Native ID-only VPC detail
  navigation, shared detail Back, and filter Reset.

## v0.1.3 — 2026-11-18

Published with verified Linux amd64/arm64 archives and images in both registries.

- Fold Assets navigation into one Inventory workspace and keep lists
  cross-account.
- Collapse extra VPC, firewall, instance and database filters behind More
  filters, and remove the Firewalls list inventory notice.
- Add native GKE authentication through an existing GCP Service Account Cloud
  Key, with additive migration 00020.

## v0.1.2 — 2026-11-12

Published with verified Linux amd64/arm64 archives and images in both registries.

- Repair the RBAC menu integration expectation for Container Management.
- Make custom-grant timestamp preservation checks use persisted database
  precision, with a deterministic nanosecond fixture.
- Remove the permission-cache TTL test's dependence on database timing.
- Carry the accepted v0.1.1 container navigation and read-only Kubernetes storage
  functionality through the complete native artifact release pipeline.

## v0.1.1 — 2026-11-12

- Replace workspace tabs with single-page sidebar navigation.
- Add the Container Management group with Kubernetes and an empty Docker page.
- Consolidate Kubernetes into Clusters, Nodes, Namespaces, Workloads, Network, Storage and Configs; remove the redundant heading card.
- Add read-only PV/PVC/StorageClass inventory and top-right resource-type controls.
- Update routes, permissions and idempotent menu seeding while preserving legacy URLs, menu IDs and custom grants.
- Publish directly as a source release at the operator's request, without waiting for CI or verifying release artifacts. No binary attachments or versioned-image availability are asserted.

## v0.1.0 — 2026-11-06

The first versioned release was published on 2026-11-06 (UTC), after final operator review of the verified draft.

- Self-hosted Go binary with embedded Vue UI, PostgreSQL 17 and Docker Compose deployment.
- Authentication, RBAC, menu administration and audit records.
- Encrypted credential vault for kubeconfigs and typed AWS/Aliyun AK/SK and GCP Service Account JSON.
- Read-only Kubernetes inspection and log streaming, plus Helm application management.
- Read-only AWS, Aliyun and GCP inventory with provider-native resource storage, shared lists/details, Firewalls and asynchronous sync history.
- English and Simplified Chinese UI, light/dark themes and workspace tabs.
- Fresh migration baseline ending at 00019. Historical 00022/00023/00028 databases require recreation; see [recovery](docs/operations/recovery.md).
- MIT License and installation, contribution and release documentation.

The operator confirmed real-cloud acceptance of `main-1bbb8fe` on 2026-11-05. That report is separate from completed verification of the exact versioned artifacts and Release publication; no Production rollout or database recreation was performed for this release.
