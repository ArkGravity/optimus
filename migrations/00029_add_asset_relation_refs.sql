-- +goose Up
-- Phase 2 relationship references. NULL means "not collected for the current
-- snapshot" (rows from before this migration until their unit's next
-- successful sweep, or a provider pair that does not collect it); an empty
-- string or empty array means "observed: none". Arrays are canonical
-- (sorted, de-duplicated), enforced by the collectors (see the CHECKs).
ALTER TABLE aws_instances    ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_instances ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aws_databases    ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL,
                             ADD COLUMN firewall_refs TEXT[] NULL;
ALTER TABLE aliyun_databases ADD COLUMN network_ref   TEXT   NULL,
                             ADD COLUMN subnet_refs   TEXT[] NULL;
ALTER TABLE gcp_databases    ADD COLUMN network_ref   TEXT   NULL;

-- The CHECKs bound only the array shape (one dimension from index 1, no NULL
-- element) with an inlinable expression; the CASE keeps array_position away
-- from multidimensional arrays, where it raises instead of returning. Byte
-- order, uniqueness and the 128-character bound are enforced by
-- resource.CanonicalRefs in every collector: a per-row canonical-order CHECK
-- (aap_valid_text_array) re-evaluated on every zero-change upsert broke the
-- publish budget (Phase 2 PR 3 measurements).
ALTER TABLE aws_instances    ADD CONSTRAINT ck_aws_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END);
ALTER TABLE aliyun_instances ADD CONSTRAINT ck_aliyun_instances_firewall_refs
  CHECK (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END);
ALTER TABLE aws_databases    ADD CONSTRAINT ck_aws_databases_refs
  CHECK ((subnet_refs IS NULL OR CASE WHEN cardinality(subnet_refs) = 0 THEN TRUE
    WHEN array_ndims(subnet_refs) = 1 AND array_lower(subnet_refs, 1) = 1 THEN array_position(subnet_refs, NULL) IS NULL ELSE FALSE END)
     AND (firewall_refs IS NULL OR CASE WHEN cardinality(firewall_refs) = 0 THEN TRUE
    WHEN array_ndims(firewall_refs) = 1 AND array_lower(firewall_refs, 1) = 1 THEN array_position(firewall_refs, NULL) IS NULL ELSE FALSE END));
ALTER TABLE aliyun_databases ADD CONSTRAINT ck_aliyun_databases_refs
  CHECK (subnet_refs IS NULL OR CASE WHEN cardinality(subnet_refs) = 0 THEN TRUE
    WHEN array_ndims(subnet_refs) = 1 AND array_lower(subnet_refs, 1) = 1 THEN array_position(subnet_refs, NULL) IS NULL ELSE FALSE END);

-- Reverse firewall reads (R3.rev, R7.rev) filter on the account/region
-- prefix of the key-tuple indexes; GIN indexes on firewall_refs cost every
-- publish more than they save those reads.
CREATE INDEX idx_aws_instances_subnet           ON aws_instances    (cloud_account_id, region, subnet_id);
CREATE INDEX idx_aws_databases_network_ref      ON aws_databases    (cloud_account_id, region, network_ref);
CREATE INDEX idx_aliyun_databases_network_ref   ON aliyun_databases (cloud_account_id, region, network_ref);
CREATE INDEX idx_gcp_databases_network_ref      ON gcp_databases    (cloud_account_id, network_ref);

-- +goose Down
DROP INDEX IF EXISTS idx_gcp_databases_network_ref, idx_aliyun_databases_network_ref,
  idx_aws_databases_network_ref, idx_aws_instances_subnet;
ALTER TABLE aliyun_databases DROP CONSTRAINT IF EXISTS ck_aliyun_databases_refs,
  DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aws_databases DROP CONSTRAINT IF EXISTS ck_aws_databases_refs,
  DROP COLUMN IF EXISTS firewall_refs, DROP COLUMN IF EXISTS subnet_refs, DROP COLUMN IF EXISTS network_ref;
ALTER TABLE gcp_databases DROP COLUMN IF EXISTS network_ref;
ALTER TABLE aliyun_instances DROP CONSTRAINT IF EXISTS ck_aliyun_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
ALTER TABLE aws_instances DROP CONSTRAINT IF EXISTS ck_aws_instances_firewall_refs,
  DROP COLUMN IF EXISTS firewall_refs;
