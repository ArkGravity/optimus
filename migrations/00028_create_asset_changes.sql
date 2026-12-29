-- +goose Up
-- 1B-2 change records: one row per asset entry, update or exit. run_id and
-- round_id carry no foreign key; change and run retention are independent.
CREATE TABLE assets_changes (
  id                   BIGSERIAL PRIMARY KEY,
  cloud_account_id     BIGINT      NOT NULL REFERENCES cloud_accounts(id),
  provider             VARCHAR(16) NOT NULL,
  family               VARCHAR(16) NOT NULL,
  asset_row_id         BIGINT      NOT NULL,
  native_id            TEXT        NOT NULL,
  region               VARCHAR(64) NOT NULL DEFAULT '',
  kind                 VARCHAR(16) NOT NULL,
  evidence             VARCHAR(16) NOT NULL,   -- sweep | local_scope
  changed_fields       TEXT[]      NOT NULL DEFAULT '{}',
  before               JSONB       NULL,
  after                JSONB       NULL,
  projection_version   SMALLINT    NOT NULL,
  previous_observed_at TIMESTAMPTZ NULL,
  observed_at          TIMESTAMPTZ NOT NULL,
  asset_deleted_at     TIMESTAMPTZ NULL,       -- exits: the tombstone written
  recorded_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  source               VARCHAR(16) NOT NULL,
  scope_revision       BIGINT      NOT NULL,
  run_id               BIGINT      NULL,       -- no FK
  round_id             BIGINT      NULL,       -- no FK
  trigger              VARCHAR(16) NULL,
  triggered_by_user_id BIGINT      NULL REFERENCES users(id),
  CONSTRAINT ck_assets_changes_provider CHECK (provider IN ('aws','aliyun','gcp')),
  CONSTRAINT ck_assets_changes_family CHECK (family IN ('instance','vpc','subnet','firewall','database')),
  CONSTRAINT ck_assets_changes_kind CHECK (kind IN ('first_seen','updated','missing_sweep','reappeared','scope_removed','account_deleted')),
  CONSTRAINT ck_assets_changes_source CHECK (
       (source = 'sync' AND kind IN ('first_seen','updated','missing_sweep','reappeared') AND run_id IS NOT NULL AND round_id IS NOT NULL)
    OR (source = 'scope_change' AND kind = 'scope_removed' AND evidence = 'local_scope' AND run_id IS NULL AND round_id IS NULL)
    OR (source = 'account_delete' AND kind = 'account_deleted' AND evidence = 'local_scope' AND run_id IS NULL AND round_id IS NULL)),
  CONSTRAINT ck_assets_changes_exit CHECK (kind NOT IN ('missing_sweep','scope_removed','account_deleted') OR asset_deleted_at IS NOT NULL),
  CONSTRAINT ck_assets_changes_updated CHECK (kind <> 'updated' OR cardinality(changed_fields) > 0)
);
CREATE INDEX idx_assets_changes_asset ON assets_changes(provider, family, asset_row_id, observed_at DESC, id DESC);
CREATE INDEX idx_assets_changes_account ON assets_changes(cloud_account_id, observed_at DESC, id DESC);
CREATE INDEX idx_assets_changes_recorded_brin ON assets_changes USING BRIN (recorded_at);

-- +goose Down
DROP TABLE assets_changes;
