-- +goose Up
-- Shared value lists for the Phase 2 edge units and families of all three
-- providers; 00031–00033 only add tables. Applied with every writer
-- drained: each swap holds ACCESS EXCLUSIVE until commit, including its
-- validation scan (duration measured, docs/architecture/inventory.md).
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning','network_edge','route'));
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database','eip','nat_gateway','route_table'));

-- +goose Down
-- A populated edge schema is never downgraded: deleting rows would leave
-- final counts, coverage, fences and baselines inconsistent. Restore the
-- pre-upgrade backup instead.
-- +goose StatementBegin
DO $$ BEGIN
  IF EXISTS (SELECT 1 FROM assets_sync_runs WHERE resource_type IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_sync_units WHERE resource_type IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_sync_runs h CROSS JOIN LATERAL unnest(h.planned_units) AS e(u)
                WHERE h.planned_units IS NOT NULL AND split_part(e.u, '/', 1) IN ('network_edge','route'))
     OR EXISTS (SELECT 1 FROM assets_changes WHERE family IN ('eip','nat_gateway','route_table')) THEN
    RAISE EXCEPTION 'populated edge schema: restore from backup';
  END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE assets_changes DROP CONSTRAINT ck_assets_changes_family;
ALTER TABLE assets_changes ADD CONSTRAINT ck_assets_changes_family CHECK (family IN
  ('instance','vpc','subnet','firewall','database'));
ALTER TABLE assets_sync_runs DROP CONSTRAINT ck_assets_sync_run_resource_type;
ALTER TABLE assets_sync_runs ADD CONSTRAINT ck_assets_sync_run_resource_type CHECK (resource_type IN
  ('instance','network','database','security_group','subnet','firewall','planning'));
