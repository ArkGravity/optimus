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
| v0.1.6 (withdrawn) | 00022 | Docker Compose GitOps (old `00022_create_docker_compose.sql`) |
| v0.1.7 (unreleased) | 00023 | Git repositories under Credentials (`00022_create_credentials_git_repos.sql`) and Docker Compose GitOps (`00023_create_docker_compose.sql`) |

v0.1.6's `00022_create_docker_compose.sql` was rewritten on 2026-12-22 at the
operator's request: it was split into `00022_create_credentials_git_repos.sql`
and `00023_create_docker_compose.sql`, and `docker_git_repos` became
`credentials_git_repos`. Databases created by v0.1.6 are not on the supported
lineage and must be recreated.

The v0.1.0–v0.1.4 GitHub Releases, attachments and tags were removed on
2026-12-16 at the operator's request, together with their release notes and
records; their versioned images remain in both registries.

Published migrations are immutable; the 00022 rewrite above is the only
exception.

## Releases

| Version | Date | GitHub Release | Source commit | Annotated tag object |
| --- | --- | --- | --- | --- |
| v0.1.6 (withdrawn) | 2026-12-15 | `483905034` | `ad71ab3e6e79356249db019a235df003877fcbed` | `742ee64648e1b49d3b9e2dcced0aa877878f789b` |
| v0.1.5 | 2026-12-10 | `477134350` | `46019609daad5dc31a5c6ac67bc2db37dbfab4ba` | `a909d26b562d8ba0233832bd78a5baf9cc77c3d5` |
| v0.1.4 (removed) | 2026-11-18 | `450662295` | `9fabf263003c525668fe1f4b11da46026ce0f571` | `50c0dfe94077fa40618c3299ac897f9e35a9f7c2` |
| v0.1.3 (removed) | 2026-11-18 | `450441441` | `29a966d63a05f17894b468f5ba4cd3ea0a6bcdc4` | `80b317f9cf96a770d044a19b348ca1f68af6bc13` |
| v0.1.2 (removed) | 2026-11-12 | `443492677` | `c610ee11de8ad3a889f784897d9eaa534ce22f2a` | `d6c9f82e01fb577960eae14f52e4e7bdb24deef9` |
| v0.1.1 (removed) | 2026-11-12 | `443447913` | `bdab35a1beef238f0738d66a100e54dbf6481b77` | `442c8100757b424364c5495820f13c2b00042c0c` |
| v0.1.0 (removed) | 2026-11-06 | `437039266` | `7102a3f60b84ce9dcf978596a49e3552ea907dc5` | `f8a132fa02ee97aa1733bb055ad0c8ccb8812eb8` |

Only v0.1.5 remains on GitHub, with six verified attachments and identical
amd64/arm64 images in GHCR and Docker Hub. v0.1.6 was withdrawn on 2026-12-22
at the operator's request: its GitHub Release, attachments, tag and versioned
images in both registries are removed, together with its release notes and
record (an explicit exception to tag and image immutability). The version is
never reused; the next release is v0.1.7. The v0.1.0–v0.1.4
Releases, attachments and tags were deleted on 2026-12-16 at the operator's
request (an explicit exception to tag immutability; do not recreate them).
Their source commits remain on main and their versioned images remain in both
registries (v0.1.1 never had attachments or images). The release workflow's
publisher has repeatedly failed its immediate draft read-back on attempt 1;
rerunning reuses the tested outputs and replaces nothing.

## Acceptance records

- 2026-10-28: Production rebuilt and accepted at `d0016d0` (historical schema 00022), covering the platform, credentials, Kubernetes, Helm applications and AWS-only inventory.
- 2026-11-05: real AWS, Aliyun and GCP inventory accepted at `main-1bbb8fe`.
- 2026-11-13: native GKE authentication verified in Production at `709db86`.
- v0.1.4: published after Production acceptance of the Docker and Inventory UX revision.
- 2026-12-15: Docker Compose GitOps (migration 00022, per-host compose directory; released in v0.1.6) accepted in Production at `main-9cdd90f`.
- 2026-12-16: Production upgraded to the published v0.1.6 release (later
  withdrawn; Production is rebuilt from v0.1.7).

Per-release CI runs, artifact checksums and image digests are recorded in the [release records](releases/records/). Operator acceptance and automated artifact verification are recorded separately.

## Documentation consolidation

On 2026-12-16 the documentation was consolidated around the current product.
Removed documents (v0.1.0–v0.1.4 release notes and records, the AWS-only
inventory checklist, and every completed specification and plan, replaced by
the [architecture](architecture/README.md) documents) remain in Git history. Read them from the last commit before consolidation,
`97e150e55fb9e785a1ecf52d60473fef9d4ae51d`, for example
`git show 97e150e:docs/superpowers/plans/2026-06-11-p4-assets.md`. Manual smoke
checklists moved from `scripts/` to [testing](testing/).
