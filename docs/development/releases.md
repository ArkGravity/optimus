# Versioned releases

Published versions are listed in the [changelog](../../CHANGELOG.md); per-release CI runs, checksums and image digests are recorded in the [release records](../releases/records/).

## Release contract

Use an annotated `vX.Y.Z` tag on the reviewed main revision. Never overwrite a published version tag, image tag or release asset; publish a new version for corrections. A moving `latest` tag is not required.

Artifact releases need no source checkout or Go/Bun installation. Every release has exactly six attachments:

- `optimus_vX.Y.Z_linux_amd64.tar.gz`
- `optimus_vX.Y.Z_linux_arm64.tar.gz`
- `optimus_vX.Y.Z_deploy.tar.gz`
- `INSTALL.md`
- `IMAGES.txt`
- `SHA256SUMS`

Each binary archive contains `optimus`, `configs/config.yaml`, `LICENSE` and `INSTALL.md`. Build binaries with embedded UI/migrations and `CGO_ENABLED=0`. The deployment archive contains a no-build `docker-compose.yml`, version-pinned `.env.example`, `LICENSE` and `INSTALL.md`. Its secrets require generation before startup.

[INSTALL.md](../releases/INSTALL.md) is a standalone source template; substitute `@VERSION@` when packaging. `IMAGES.txt` records the final image references/digests for both registries. `SHA256SUMS` covers the other five attachments, not itself.

## Delivery sequence

1. Merge the release preparation PR to main. Require full CI on the exact main revision; a prose-only skipped run is insufficient. Confirm schema compatibility, license, documentation and version metadata. The versioned notes `docs/releases/vX.Y.Z.md` carry the upgrade instructions from [`docs/operations/recovery.md`](../operations/recovery.md) for every unreleased migration.
2. Create the annotated version tag on that revision. Release automation must verify tag/revision provenance and refuse existing version destinations.
3. Build each platform's release image once, extract its binary and configuration, and package the release archives. Use native Linux amd64 and arm64 jobs to execute the exact packaged binaries, including version, fresh migrate/seed and authenticated embedded UI/API smoke. Test the actual images and deployment archive, including its secrets contract, then save those tested image outputs for publication. Cross-compilation alone is not execution evidence.
4. Publish the saved, tested image bytes to GHCR and Docker Hub without rebuilding. Inspect both platform manifests and digests, confirm configuration/digest equality with the tested outputs and between registries, and verify anonymous reads of the published manifests. Record the final references and digests in `IMAGES.txt`. Do not substitute a different image after testing; main CI publishes none.
5. Render INSTALL, produce the three archives and checksum manifest, and verify the final exact attachments. Upload all six to a **draft** release with the reviewed notes and verification evidence.
6. Review the draft's tag, attachments, checksums, image digests, installation instructions and database warning. Publish only after the final review. Set the actual release date in the changelog and notes after publication is confirmed.

A tag, green source tests, operator report or draft release alone is not completed publication. If any job fails, preserve the failure evidence and fix it before proceeding; do not replace public artifacts in place.

### Retry without moving a version tag

Check out raw commit IDs rather than the Actions tag ref: checkout's fallback can
replace an annotated tag with a lightweight runner-local ref. Never move the
remote version tag to repair this. A workflow-definition repair can be reviewed
and merged to main, then retried from main with an existing stable tag:

```bash
gh workflow run release.yml --ref main -f version=vX.Y.Z
```

Manual retries are main-only and must still resolve an annotated stable tag,
select its exact source commit, verify main ancestry and require that commit's
five successful main CI jobs with the database tests and image build actually
run. The workflow run's own main revision can be newer;
artifact checkout, OCI revision metadata and binary verification use the selected
tagged source, not that newer workflow revision. A missing, lightweight, arbitrary
branch or invalid version is rejected. A defect requiring different product
source needs a new version, not replacement of an existing tag or attachment.

## Database compatibility

Published migrations are immutable; a release may only append new ones, and
each release must upgrade the previous head in place. The Status section of
[AGENTS.md](../../AGENTS.md) records the current schema head and the next
migration number. Keep the API specification's version independent from the product
release version. See [upgrade and recovery](../operations/recovery.md).

## Verification record

Record the exact Git revision, source CI run, native platform and actual-image smoke results, archive checksums, image digests, published manifest/configuration equality, anonymous manifest reads and draft review. Do not record planned checks as passed. The release containing 00028 records the deployment date per environment in its release record; per-unit coverage and gaps are read from `assets_sync_units`. Real-provider acceptance should identify the operator, revision and date without exposing credentials or raw SDK responses. Production deployment remains an operator action unless separately authorized.
