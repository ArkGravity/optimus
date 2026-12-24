-- +goose Up
CREATE TABLE user_groups (
    id          BIGSERIAL PRIMARY KEY,
    code        VARCHAR(64)  NOT NULL,
    name        VARCHAR(128) NOT NULL,
    description VARCHAR(512) NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at  TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at  TIMESTAMPTZ
);

CREATE INDEX idx_user_groups_deleted_at ON user_groups (deleted_at);

CREATE UNIQUE INDEX user_groups_code_uniq ON user_groups (code) WHERE deleted_at IS NULL;

CREATE TABLE user_group_members (
    group_id   BIGINT      NOT NULL REFERENCES user_groups (id) ON DELETE CASCADE,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (group_id, user_id)
);

CREATE INDEX idx_user_group_members_user_id ON user_group_members (user_id);

-- +goose Down
DROP TABLE user_group_members;
DROP TABLE user_groups;
