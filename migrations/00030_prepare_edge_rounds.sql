-- +goose Up
-- Shared value lists for the Phase 2 edge units and families of all three
-- providers: the run resource-type and change-family lists need no further
-- widening in 00031–00033 (00031 still replaces the data-policy family
-- CHECK; 00031–00033 add the edge tables). Applied with every writer
-- drained: each swap holds ACCESS EXCLUSIVE until commit, including its
-- validation scan (duration measured, docs/architecture/inventory.md).
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route'));
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table'));
-- Deduplicated, immutable round plans (Phase 2 PR 4 rounds-storage
-- decision). The UNIQUE index is on the hash: a plan array can exceed
-- the btree row limit. plan_hash = sha256 over, per element in order,
-- decimal UTF-8 byte length || ':' || UTF-8 element (runs.PlanHash).
CREATE TABLE assets_sync_plans (
  id        BIGSERIAL PRIMARY KEY,
  plan_hash BYTEA  NOT NULL UNIQUE,
  units     TEXT[] NOT NULL CHECK (cardinality(units) > 0)
);
ALTER TABLE assets_sync_runs ADD COLUMN plan_id BIGINT NULL REFERENCES assets_sync_plans(id) ON DELETE RESTRICT;
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_planned;
-- Backfill (writers drained): distinct plans, then every planned head,
-- open heads included; the reaper closes those through the effective plan.
INSERT INTO assets_sync_plans (plan_hash, units)
SELECT (SELECT sha256(string_agg(convert_to(octet_length(convert_to(x.e, 'UTF8'))::text || ':', 'UTF8') || convert_to(x.e, 'UTF8'), ''::bytea ORDER BY x.o))
        FROM unnest(d.u) WITH ORDINALITY AS x(e, o)), d.u
FROM (SELECT DISTINCT planned_units AS u FROM assets_sync_runs WHERE planned_units IS NOT NULL) d;
UPDATE assets_sync_runs r SET plan_id = p.id, planned_units = NULL
FROM assets_sync_plans p WHERE r.planned_units = p.units;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_planned CHECK (
     (planned_units IS NULL AND plan_id IS NULL)
  OR (resource_type = 'planning' AND (
       (planned_units IS NOT NULL AND plan_id IS NULL AND cardinality(planned_units) > 0)
    OR (planned_units IS NULL AND plan_id IS NOT NULL))));
DROP INDEX idx_assets_sync_runs_open_heads;
CREATE INDEX idx_assets_sync_runs_open_heads ON assets_sync_runs(id)
  WHERE resource_type = 'planning' AND (planned_units IS NOT NULL OR plan_id IS NOT NULL) AND closed_at IS NULL;
-- The live branch of the round derivation reads its few heads index-only,
-- like the stored branch reads idx_assets_sync_runs_rounds. Without the
-- INCLUDE columns the planner estimates final_planned IS NULL from the
-- whole table (children included) and scans every head of the rounds
-- index instead (Phase 2 PR 4 perf fix, docs/architecture/inventory.md).
DROP INDEX idx_assets_sync_runs_live_heads;
CREATE INDEX idx_assets_sync_runs_live_heads ON assets_sync_runs(cloud_account_id, id DESC)
  INCLUDE (status, error_code, round_version, started_at, expires_at, closed_at)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL;
-- RESTRICT checks and the prune sweep probe heads by plan.
CREATE INDEX idx_assets_sync_runs_plan ON assets_sync_runs(plan_id) WHERE plan_id IS NOT NULL;

-- +goose Down
-- A populated edge schema is never downgraded: deleting rows would leave
-- final counts, coverage, fences and baselines inconsistent. Restore the
-- pre-upgrade backup instead.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM assets_sync_runs WHERE resource_type IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_sync_units WHERE resource_type IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_sync_runs h LEFT JOIN assets_sync_plans p ON p.id = h.plan_id
                CROSS JOIN LATERAL unnest(COALESCE(p.units, h.planned_units)) AS e(u)
                WHERE split_part(e.u, '/', 1) IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_changes WHERE family IN ('eip','nat_gateway','route_table')) THEN
    RAISE EXCEPTION 'populated edge schema: restore from backup';
  END IF;
END $$;
-- +goose StatementEnd
-- Re-inline every head's plan. Unreferenced plans are no head's effective
-- plan and are dropped with the table.
DROP INDEX idx_assets_sync_runs_plan, idx_assets_sync_runs_open_heads, idx_assets_sync_runs_live_heads;
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_planned;
UPDATE assets_sync_runs r SET planned_units = p.units, plan_id = NULL FROM assets_sync_plans p WHERE r.plan_id = p.id;
ALTER TABLE assets_sync_runs DROP COLUMN plan_id;
DROP TABLE assets_sync_plans;
-- 00027 definitions, verbatim.
ALTER TABLE assets_sync_runs
  ADD CONSTRAINT ck_assets_sync_run_planned CHECK (planned_units IS NULL OR (resource_type = 'planning' AND cardinality(planned_units) > 0));
CREATE INDEX idx_assets_sync_runs_open_heads ON assets_sync_runs(id)
  WHERE resource_type = 'planning' AND planned_units IS NOT NULL AND closed_at IS NULL;
CREATE INDEX idx_assets_sync_runs_live_heads ON assets_sync_runs(cloud_account_id, id DESC)
  WHERE resource_type = 'planning' AND parent_run_id IS NULL AND final_planned IS NULL;
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database'));
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning'));
