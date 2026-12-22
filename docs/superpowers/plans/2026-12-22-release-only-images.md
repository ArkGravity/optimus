# Release-only image publication Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** main CI stops publishing images; release eligibility still requires a full-check CI run.

**Spec:** `docs/superpowers/specs/2026-12-22-release-only-images-design.md`

## Global Constraints

- Keep `-race -count=1`, QEMU before Buildx, dual-platform `Docker build` with `push: false`.
- Release validation stays fail-closed on malformed or missing API data.

## Review Focus

- A prose-only head commit (key steps `skipped`) must not be releasable.
- A run whose key step is missing (renamed workflow) must not be releasable.

### Task 1: Release validation requires full-check steps

**Files:** `scripts/release/validate.py`, `scripts/release/test_release.py`

- [ ] Write failing tests in `test_release.py`: fixtures give every job a
  `steps` list; with the publish job removed from fixtures validation passes;
  `Database tests` step `skipped` → fail; `Build dual-platform image` step
  missing → fail.
- [ ] Run `make test-release` → the new tests FAIL.
- [ ] Implement: `JOBS` without "Publish image to GHCR and Docker Hub";
  `REQUIRED_STEPS = {"Backend database tests": "Database tests", "Docker build": "Build dual-platform image"}`;
  each must appear exactly in its job's `steps` with conclusion `success`.
- [ ] Run `make test-release` → PASS.

### Task 2: CI workflow and docs

**Files:** `.github/workflows/ci.yml`, `docs/development/ci.md`,
`docs/development/releases.md`, `AGENTS.md`, `.env.example`

- [ ] Delete the `image` job and `backend-dbtest.outputs`; name the steps
  `Database tests` and `Build dual-platform image`.
- [ ] Parse check: `python3 -c 'import yaml,sys;yaml.safe_load(open(".github/workflows/ci.yml"))'`.
- [ ] Update docs; `grep -rn "main-<short-sha>\|Publish image" docs AGENTS.md .env.example .github scripts` shows only history.
- [ ] Commit, push, PR.
