-- +goose Up
-- Array shape guard: NULL-free, one-dimensional with lower bound 1 (or empty),
-- every element at most max_len characters. When must_be_canonical is true the
-- array must also be duplicate-free and sorted in byte order (COLLATE "C"), the
-- canonical form services must write (families: database, firewall, instance,
-- network).
-- +goose StatementBegin
CREATE FUNCTION aap_valid_text_array(a TEXT[], max_len INT, must_be_canonical BOOLEAN)
RETURNS BOOLEAN LANGUAGE sql IMMUTABLE AS $$
    SELECT a IS NOT NULL
        AND (cardinality(a) = 0 OR (array_ndims(a) = 1 AND array_lower(a, 1) = 1))
        AND array_position(a, NULL) IS NULL
        AND NOT EXISTS (SELECT 1 FROM unnest(a) AS e WHERE char_length(e) > max_len)
        AND (NOT must_be_canonical
             OR a = ARRAY(SELECT e FROM unnest(a) AS e GROUP BY e ORDER BY e COLLATE "C"))
$$;
-- +goose StatementEnd

-- tag_exact must be a JSON object of at most 10 pairs whose values are all
-- strings; keys and values are at most 128 characters.
-- +goose StatementBegin
CREATE FUNCTION aap_valid_tag_exact(t JSONB)
RETURNS BOOLEAN LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN t IS NOT NULL AND jsonb_typeof(t) = 'object' THEN
        (SELECT count(*) FROM jsonb_each(t)) <= 10
        AND NOT EXISTS (
            SELECT 1 FROM jsonb_each(t) AS kv
            WHERE jsonb_typeof(kv.value) <> 'string'
               OR char_length(kv.key) > 128
               OR char_length(kv.value #>> '{}') > 128)
    ELSE FALSE END
$$;
-- +goose StatementEnd
CREATE TABLE asset_access_policies (
    id               BIGSERIAL PRIMARY KEY,
    name             VARCHAR(128) NOT NULL,
    description      VARCHAR(512) NOT NULL DEFAULT '',
    user_id          BIGINT REFERENCES users (id) ON DELETE CASCADE,
    group_id         BIGINT REFERENCES user_groups (id) ON DELETE CASCADE,
    role_id          BIGINT REFERENCES roles (id) ON DELETE CASCADE,
    kind             VARCHAR(16)  NOT NULL,
    account_mode     VARCHAR(8)   NOT NULL,
    cloud_account_id BIGINT REFERENCES cloud_accounts (id) ON DELETE RESTRICT,
    families         TEXT[]       NOT NULL DEFAULT '{}',
    regions          TEXT[]       NOT NULL DEFAULT '{}',
    name_pattern     VARCHAR(128),
    tag_exact        JSONB        NOT NULL DEFAULT '{}',
    tag_present      TEXT[]       NOT NULL DEFAULT '{}',
    action           VARCHAR(16),
    created_by       BIGINT,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_aap_one_subject CHECK (num_nonnulls(user_id, group_id, role_id) = 1),
    CONSTRAINT chk_aap_kind CHECK (kind IN ('resource_read', 'account_action')),
    CONSTRAINT chk_aap_account_mode CHECK (account_mode IN ('one', 'all')),
    CONSTRAINT chk_aap_account_ref CHECK ((account_mode = 'one') = (cloud_account_id IS NOT NULL)),
    CONSTRAINT chk_aap_resource_read CHECK (
        kind <> 'resource_read' OR (
            cardinality(families) BETWEEN 1 AND 4
            AND families <@ ARRAY['instance', 'network', 'firewall', 'database']::TEXT[]
            AND action IS NULL
        )
    ),
    CONSTRAINT chk_aap_account_action CHECK (
        kind <> 'account_action' OR (
            action IS NOT NULL AND action IN ('operate', 'manage')
            AND families = '{}'
            AND regions = '{}'
            AND name_pattern IS NULL
            AND tag_exact = '{}'::JSONB
            AND tag_present = '{}'
        )
    ),
    CONSTRAINT chk_aap_conditions_families CHECK (
        (regions = '{}' AND name_pattern IS NULL AND tag_exact = '{}'::JSONB AND tag_present = '{}')
        OR families <@ ARRAY['instance', 'database']::TEXT[]
    ),
    CONSTRAINT chk_aap_regions_need_account CHECK (regions = '{}' OR account_mode = 'one'),
    CONSTRAINT chk_aap_tag_exact_valid CHECK (aap_valid_tag_exact(tag_exact)),
    CONSTRAINT chk_aap_families_shape CHECK (aap_valid_text_array(families, 16, TRUE)),
    CONSTRAINT chk_aap_regions_shape CHECK (aap_valid_text_array(regions, 128, FALSE)),
    CONSTRAINT chk_aap_tag_present_shape CHECK (aap_valid_text_array(tag_present, 128, FALSE)),
    CONSTRAINT chk_aap_limits CHECK (
        cardinality(regions) <= 50
        AND cardinality(tag_present) <= 10
        AND char_length(name_pattern) <= 128
    )
);

CREATE INDEX idx_aap_user_id ON asset_access_policies (user_id);
CREATE INDEX idx_aap_group_id ON asset_access_policies (group_id);
CREATE INDEX idx_aap_role_id ON asset_access_policies (role_id);
CREATE INDEX idx_aap_cloud_account_id ON asset_access_policies (cloud_account_id);

-- +goose Down
DROP TABLE asset_access_policies;
DROP FUNCTION aap_valid_tag_exact(JSONB);
DROP FUNCTION aap_valid_text_array(TEXT[], INT, BOOLEAN);
