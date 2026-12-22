-- +goose Up
-- credentials_git_repos holds Git repository connections shared by features
-- (Docker Compose today). Tokens are vault-encrypted and write-only; SSH
-- repositories reference an SSH key credential. Rows are hard-deleted like
-- every other credential.
CREATE TABLE credentials_git_repos (
    id                   BIGSERIAL    PRIMARY KEY,
    name                 VARCHAR(128) NOT NULL,
    description          TEXT         NOT NULL DEFAULT '',
    url                  VARCHAR(512) NOT NULL,
    auth_type            VARCHAR(16)  NOT NULL,
    ssh_key_id           BIGINT       REFERENCES credentials_ssh_keys(id) ON DELETE RESTRICT,
    username             VARCHAR(128) NOT NULL DEFAULT '',
    token_enc            BYTEA,
    host_key_fingerprint VARCHAR(128),
    last_checked_at      TIMESTAMPTZ,
    last_check_ok        BOOLEAN,
    last_check_error     TEXT         NOT NULL DEFAULT '',
    created_by_user_id   BIGINT       REFERENCES users(id) ON DELETE SET NULL,
    created_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    CONSTRAINT credentials_git_repos_auth_shape CHECK (
        (auth_type = 'none' AND ssh_key_id IS NULL AND token_enc IS NULL) OR
        (auth_type = 'ssh_key' AND ssh_key_id IS NOT NULL AND token_enc IS NULL) OR
        (auth_type = 'token' AND ssh_key_id IS NULL AND token_enc IS NOT NULL)
    )
);

CREATE UNIQUE INDEX credentials_git_repos_name_unique ON credentials_git_repos(name);
CREATE INDEX credentials_git_repos_ssh_key_id_idx
    ON credentials_git_repos(ssh_key_id) WHERE ssh_key_id IS NOT NULL;

-- +goose Down
DROP TABLE credentials_git_repos;
