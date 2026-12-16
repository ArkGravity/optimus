# Project history

Background for reading older designs, plans and release notes. Current instructions live in the [guides](README.md).

## Repository layout

The original `logic3579/optimus` monorepo was split on 2026-09-14 into `optimus-be` and `optimus-fe`, then merged back into this repository on 2026-09-24 with both split histories preserved (design: `docs/superpowers/specs/2026-09-24-monorepo-single-binary-design.md` at commit `97e150e`). The split repositories and the original monorepo were deleted, so pre-split commit IDs do not resolve here.

Read old paths and commands with this mapping:

- `optimus-be/` is the repository root; `optimus-fe/` is `web/`.
- `deploy/` and the split-era frontend `Dockerfile`/`nginx.conf` were replaced by the root `Dockerfile` and `docker-compose.yml`; the binary serves the UI.
- `cmd/server`, `cmd/migrate`, `cmd/seed` and `cmd/vault-keygen` are now `optimus server|migrate|seed|vault-keygen`.
- The Go module is `github.com/ArkGravity/optimus`, formerly `optimus-be`.

## Migration numbering

Before v0.1.0, development and the first Production deployment used migrations numbered up to 00022, 00023 and finally 00028. For v0.1.0 they were consolidated into a fresh 19-file baseline with the same 31 business tables and final constraints.

| Release | Schema head | Change |
| --- | --- | --- |
| v0.1.0–v0.1.2 | 00019 | Fresh baseline |
| v0.1.3 | 00020 | Native GKE credential bindings |
| v0.1.4–v0.1.5 | 00021 | Docker hosts |
| v0.1.6 | 00022 | Docker Compose GitOps |

The v0.1.0–v0.1.4 GitHub Releases, attachments and tags were removed on
2026-12-16 at the operator's request, together with their release notes and
records; their versioned images remain in both registries.

Published migrations are immutable.

## Acceptance records

- 2026-10-28: Production rebuilt and accepted at `d0016d0` (historical schema 00022), covering P0–P4 with AWS-only inventory.
- 2026-11-05: real AWS, Aliyun and GCP inventory accepted at `main-1bbb8fe`.
- 2026-11-13: native GKE authentication verified in Production at `709db86`.
- v0.1.4: published after Production acceptance of the Docker and Inventory UX revision.
- 2026-12-15: Docker Compose GitOps (migration 00022, per-host compose directory; released in v0.1.6) accepted in Production at `main-9cdd90f`.

Per-release CI runs, artifact checksums and image digests are recorded in the [release records](releases/records/). Operator acceptance and automated artifact verification are recorded separately.

## Documentation consolidation

On 2026-12-16 the documentation was consolidated around the current product.
Removed documents (v0.1.0–v0.1.4 release notes and records, the AWS-only
inventory checklist, and every completed specification and plan, replaced by
the [architecture](architecture/README.md) documents) remain in Git history. Read them from the last commit before consolidation,
`97e150e55fb9e785a1ecf52d60473fef9d4ae51d`, for example
`git show 97e150e:docs/superpowers/plans/2026-06-11-p4-assets.md`. Manual smoke
checklists moved from `scripts/` to [testing](testing/).
