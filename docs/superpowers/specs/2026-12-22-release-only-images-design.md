# Release-only image publication — design

## Intent

Images are published only by the release workflow. main CI stops pushing
`main-<short-sha>` images to GHCR and Docker Hub: they were never used by
releases (the release workflow builds, smoke-tests and publishes its own
bytes) and only accumulated registry clutter.

## Goals

- `ci.yml` keeps every gate (web, backend quality, unit, database, dual-platform
  Docker build without push) and loses the `image` publishing job.
- Release eligibility stays fail-closed: the tagged commit must have a
  successful main push CI run in which the full checks actually ran.

## Non-goals

- No change to the release workflow's build, smoke, publish or draft steps.
- No cleanup of existing registry tags (done by the operator).
- No `latest` tag or nightly images.

## Approaches

1. **Drop the job and the job name from `validate.py`** — simple, but loses
   the guarantee the publish job provided implicitly: it only ran when the
   classifier ran full checks, so a prose-only head commit (database tests and
   Docker build skipped as steps, jobs still green) could be tagged.
2. **Drop the job and require the key steps to have run** (chosen) — the jobs
   API returns each job's steps; `validate.py` requires the database test step
   of "Backend database tests" and the image build step of "Docker build" to
   conclude `success` (not `skipped`). Release-preparation PRs touch
   `docs/releases/`, which always triggers full checks, so the normal flow is
   unaffected.
3. Make the release workflow rerun the full test suite — duplicates CI and
   lengthens releases for no added guarantee.

## Design

- `ci.yml`: delete the `image` job and the now-unused `backend-dbtest`
  `outputs`; give the two key steps stable names, `Database tests` and
  `Build dual-platform image`.
- `scripts/release/validate.py`: five required jobs; additionally the steps
  above must exist and conclude `success`. Error message names the missing
  full-check run.
- `scripts/release/test_release.py`: fixtures carry steps; a skipped or
  missing key step fails validation; the old publish job is no longer needed.
- Docs: `docs/development/ci.md`, `docs/development/releases.md`, AGENTS.md
  (Repository and Delivery), `.env.example` published-image comment.

## Consequence

Between releases there is no pullable image; deploying an unreleased main
revision means building locally (`docker compose up -d --build`).
