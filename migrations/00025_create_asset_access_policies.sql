-- +goose Up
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
    CONSTRAINT chk_aap_tag_exact_object CHECK (jsonb_typeof(tag_exact) = 'object'),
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
