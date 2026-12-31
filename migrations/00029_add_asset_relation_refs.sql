-- +goose Up
-- Phase 2 relationship references. NULL means "not collected for the current
-- snapshot" (rows from before this migration until their unit's next
-- successful sweep, or a provider pair that does not collect it); an empty
-- string or empty array means "observed: none". Arrays are canonical
-- (sorted, de-duplicated) like policy arrays.
ALTER TABLE aws_instances    ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_instances ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aws_databases    ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL,
                             ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_databases ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL;
ALTER TABLE gcp_databases    ADD COLUMN network_ref   TEXT   NULL;

ALTER TABLE aws_instances    ADD CONSTRAINT ck_aws_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true));
ALTER TABLE aliyun_instances ADD CONSTRAINT ck_aliyun_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true));
ALTER TABLE aws_databases    ADD CONSTRAINT ck_aws_databases_refs
  CHECK ((subnet_refs IS NULL OR aap_valid_text_array(subnet_refs, 128, true))
     AND (firewall_refs IS NULL OR aap_valid_text_array(firewall_refs, 128, true)));
ALTER TABLE aliyun_databases ADD CONSTRAINT ck_aliyun_databases_refs
  CHECK (subnet_refs IS NULL OR aap_valid_text_array(subnet_refs, 128, true));

CREATE INDEX idx_aws_instances_firewall_refs    ON aws_instances    USING GIN (firewall_refs);
CREATE INDEX idx_aliyun_instances_firewall_refs ON aliyun_instances USING GIN (firewall_refs);
CREATE INDEX idx_aws_instances_subnet           ON aws_instances    (cloud_account_id, region, subnet_id);
CREATE INDEX idx_aws_databases_network_ref      ON aws_databases    (cloud_account_id, region, network_ref);
CREATE INDEX idx_aws_databases_firewall_refs    ON aws_databases    USING GIN (firewall_refs);
CREATE INDEX idx_aliyun_databases_network_ref   ON aliyun_databases (cloud_account_id, region, network_ref);
CREATE INDEX idx_gcp_databases_network_ref      ON gcp_databases    (cloud_account_id, network_ref);

-- +goose Down
DROP INDEX IF EXISTS idx_gcp_databases_network_ref, idx_aliyun_databases_network_ref,
  idx_aws_databases_firewall_refs, idx_aws_databases_network_ref, idx_aws_instances_subnet,
  idx_aliyun_instances_firewall_refs, idx_aws_instances_firewall_refs;
ALTER TABLE aliyun_databases DROP CONSTRAINT IF EXISTS ck_aliyun_databases_refs,
  DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aws_databases DROP CONSTRAINT IF EXISTS ck_aws_databases_refs,
  DROP COLUMN IF EXISTS firewall_refs, DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE gcp_databases DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aliyun_instances DROP CONSTRAINT IF EXISTS ck_aliyun_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
ALTER TABLE aws_instances DROP CONSTRAINT IF EXISTS ck_aws_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
