-- +goose Up
-- Attempt tokens for unit runs; fences compare against assets_sync_units.
CREATE SEQUENCE assets_sync_attempt_seq;

-- One row per (account, canonical unit), never pruned with runs.
CREATE TABLE assets_sync_units (
  cloud_account_id        BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  resource_type           VARCHAR(16) NOT NULL,
  location_type           VARCHAR(16) NOT NULL,
  location                TEXT        NOT NULL,
  region                  VARCHAR(64) NOT NULL DEFAULT '',
  zone                    VARCHAR(64) NOT NULL DEFAULT '',
  accepted_attempt        BIGINT      NULL,
  accepted_sweep_at       TIMESTAMPTZ NOT NULL,   -- initialised at first lock, see Rollout
  accepted_run_id         BIGINT      NULL,       -- no FK
  accepted_scope_revision BIGINT      NULL,
  -- 1B-2 recording state, NULL until used:
  change_baseline_at      TIMESTAMPTZ NULL,
  change_baseline_run_id  BIGINT      NULL,
  change_gap_started_at   TIMESTAMPTZ NULL,
  change_gap_ended_at     TIMESTAMPTZ NULL,
  PRIMARY KEY (cloud_account_id, resource_type, location_type, location)
);

ALTER TABLE assets_sync_runs
  ADD COLUMN parent_run_id BIGINT NULL REFERENCES assets_sync_runs(id) ON DELETE CASCADE,
  ADD COLUMN planned_units TEXT[] NULL,
  ADD COLUMN attempt BIGINT NULL,              -- unit runs only
  ADD COLUMN expires_at TIMESTAMPTZ NULL,      -- NULL for legacy rows and for new terminal skips; provenance is round_version
  ADD COLUMN closed_at TIMESTAMPTZ NULL,       -- planning heads only
  ADD COLUMN close_reason VARCHAR(24) NULL,
  ADD COLUMN round_version SMALLINT NULL,      -- 1 on every row written by 1B; NULL = legacy provenance
  -- Final round counts, written by the statement that closes a planning head
  -- (all six or none). NULL on open and legacy heads, and on heads closed
  -- while a planned child was still running; reads derive those live.
  ADD COLUMN final_planned INTEGER NULL,
  ADD COLUMN final_succeeded INTEGER NULL,
  ADD COLUMN final_empty INTEGER NULL,
  ADD COLUMN final_failed INTEGER NULL,
  ADD COLUMN final_interrupted INTEGER NULL,
  ADD COLUMN final_omitted INTEGER NULL,
  ADD CONSTRAINT ck_assets_sync_run_parent CHECK (parent_run_id IS NULL OR resource_type <> 'planning'),
  ADD CONSTRAINT ck_assets_sync_run_planned CHECK (planned_units IS NULL OR (resource_type = 'planning' AND cardinality(planned_units) > 0)),
  ADD CONSTRAINT ck_assets_sync_run_closed CHECK (
       (closed_at IS NULL AND close_reason IS NULL)
    OR (resource_type = 'planning' AND closed_at IS NOT NULL AND close_reason IS NOT NULL AND close_reason IN
       ('completed','stopped_identity','stopped_deadline','stopped_canceled','stopped_error','planning_failed','skipped','expired'))),
  ADD CONSTRAINT ck_assets_sync_run_version CHECK (round_version IS NULL OR round_version = 1),
  ADD CONSTRAINT ck_assets_sync_run_final CHECK (
       (final_planned IS NULL AND final_succeeded IS NULL AND final_empty IS NULL
        AND final_failed IS NULL AND final_interrupted IS NULL AND final_omitted IS NULL)
    OR (resource_type = 'planning' AND closed_at IS NOT NULL AND final_planned IS NOT NULL
        AND final_succeeded IS NOT NULL AND final_empty IS NOT NULL AND final_failed IS NOT NULL
        AND final_interrupted IS NOT NULL AND final_omitted IS NOT NULL));
CREATE UNIQUE INDEX uq_assets_sync_runs_child_unit ON assets_sync_runs(parent_run_id, resource_type, location_type, location)
  WHERE parent_run_id IS NOT NULL;
-- Round heads only. The included columns are everything a head's round
-- state reads when its final counts are stored, so the rounds count and the
-- state filter are index-only scans (measured in tests/perf,
-- docs/architecture/inventory.md).
CREATE INDEX idx_assets_sync_runs_rounds ON assets_sync_runs(cloud_account_id, id DESC)
  INCLUDE (status, error_code, round_version, started_at, expires_at, closed_at, final_planned, final_succeeded)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL;
CREATE INDEX idx_assets_sync_runs_running ON assets_sync_runs(expires_at, id) WHERE status = 'running';
-- Round heads without stored final counts (open, legacy, closed with a
-- running child): the live branch of the round derivation (tests/perf).
CREATE INDEX idx_assets_sync_runs_live_heads ON assets_sync_runs(cloud_account_id, id DESC)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL;
-- Open planned heads, for the reaper's closing pass (expired, children settled).
CREATE INDEX idx_assets_sync_runs_open_heads ON assets_sync_runs(id)
  WHERE resource_type = 'planning' AND planned_units IS NOT NULL AND closed_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS idx_assets_sync_runs_open_heads;
DROP INDEX IF EXISTS idx_assets_sync_runs_live_heads;
DROP INDEX IF EXISTS idx_assets_sync_runs_running;
DROP INDEX IF EXISTS idx_assets_sync_runs_rounds;
DROP INDEX IF EXISTS uq_assets_sync_runs_child_unit;
ALTER TABLE assets_sync_runs
  DROP CONSTRAINT IF EXISTS ck_assets_sync_run_final,
  DROP CONSTRAINT IF EXISTS ck_assets_sync_run_version,
  DROP CONSTRAINT IF EXISTS ck_assets_sync_run_closed,
  DROP CONSTRAINT IF EXISTS ck_assets_sync_run_planned,
  DROP CONSTRAINT IF EXISTS ck_assets_sync_run_parent,
  DROP COLUMN IF EXISTS final_omitted,
  DROP COLUMN IF EXISTS final_interrupted,
  DROP COLUMN IF EXISTS final_failed,
  DROP COLUMN IF EXISTS final_empty,
  DROP COLUMN IF EXISTS final_succeeded,
  DROP COLUMN IF EXISTS final_planned,
  DROP COLUMN IF EXISTS round_version,
  DROP COLUMN IF EXISTS close_reason,
  DROP COLUMN IF EXISTS closed_at,
  DROP COLUMN IF EXISTS expires_at,
  DROP COLUMN IF EXISTS attempt,
  DROP COLUMN IF EXISTS planned_units,
  DROP COLUMN IF EXISTS parent_run_id;
DROP TABLE IF EXISTS assets_sync_units;
DROP SEQUENCE IF EXISTS assets_sync_attempt_seq;
