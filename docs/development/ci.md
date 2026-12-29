# Continuous integration

The [CI workflow](../../.github/workflows/ci.yml) runs on main/dev pushes, pull requests and manual dispatch. Its gates are web lint/typecheck/locale parity/tests/build, backend lint/generated-artifact checks, unit races, PostgreSQL database races and a dual-platform Docker build.

## Images and registry setup

CI publishes no images. Pull requests, dev and main pushes build the
dual-platform image without pushing it, to prove the Dockerfile still builds.
Images are published only by the [release workflow](releases.md), which builds,
smoke-tests and pushes the exact tested bytes as `vX.Y.Z` to:

- `ghcr.io/arkgravity/optimus`
- `docker.io/logic3579/optimus`

Unreleased main revisions have no pullable image; build them locally with
`docker compose up -d --build`. `main-<short-sha>` tags are no longer produced.

The Docker build targets `linux/amd64` and `linux/arm64`. QEMU is set up before Buildx for runtime package installation; Bun runs on the builder's native platform and Go cross-compiles on BUILDPLATFORM with TARGETOS/TARGETARCH and CGO disabled. Provenance entries shown as `unknown/unknown` are metadata.

Release validation ([validate.py](../../scripts/release/validate.py)) requires a successful main push run of all five jobs in which the `Database tests` step of "Backend database tests" and the `Build dual-platform image` step of "Docker build" concluded `success`; a prose-only run, where those steps are skipped, is not releasable. Keep those step names stable.

The release workflow needs these Actions settings:

| Actions setting | Name | Purpose |
| --- | --- | --- |
| Secret | `DOCKERHUB_TOKEN` | Docker Hub token with write permission |
| Variable | `DOCKERHUB_USERNAME` | Login, defaults to `logic3579` |
| Variable | `DOCKERHUB_NAMESPACE` | Namespace, defaults to `logic3579` |

GHCR uses `GITHUB_TOKEN` with `packages: write`. Confirm package visibility for anonymous pulls separately. Missing Docker Hub configuration fails release publication explicitly.

## Test execution

CI stores Go caches under `tmp/go-cache` with job-specific cache keys. The classifier in [ci-changes.py](../../scripts/ci-changes.py) skips database execution and image work only for its recognized prose-only paths: `README.md`, `README_zh.md`, `AGENTS.md`, and Markdown under `docs/` or `scripts/`, except `docs/releases/`. Release notes and installation templates require full checks because they are packaged release inputs. Other new top-level documentation is also conservatively treated as requiring full checks. Web, quality and unit checks still run. Manual dispatch, unknown history and non-prose changes run the full suite.

The database job starts one disposable PostgreSQL 17 server and sets `OPTIMUS_TEST_POSTGRES_DSN`. Every test creates a unique database, applies migrations and drops only that database afterward. The DSN must point to a dedicated test server with CREATE DATABASE permission, never a shared application server. Without it, local integration tests use dockertest on Colima. `make test-int` retains `-race -count=1` while compiled artifacts are cached, with `-timeout 30m` because the assets sync dbtest package alone runs about nine minutes.

A green source CI run does not establish real-provider acceptance or release-archive/image smoke results. Record those separately in the release notes.
