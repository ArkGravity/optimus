-- +goose Up
ALTER TABLE docker_hosts ADD COLUMN host_key_fingerprint VARCHAR(128);
-- compose_root is the directory that holds every managed compose project on
-- the host. NULL until the operator sets it or the first successful
-- connection test derives <SSH user home>/optimus-compose.
ALTER TABLE docker_hosts ADD COLUMN compose_root VARCHAR(512)
    CONSTRAINT docker_hosts_compose_root_check
    CHECK (compose_root IS NULL OR (compose_root ~ '^/[A-Za-z0-9._/-]+$' AND compose_root <> '/'));

CREATE TABLE docker_git_repos (
    id                  BIGSERIAL    PRIMARY KEY,
    name                VARCHAR(128) NOT NULL,
    description         TEXT         NOT NULL DEFAULT '',
    url                 VARCHAR(512) NOT NULL,
    auth_type           VARCHAR(16)  NOT NULL,
    ssh_key_id          BIGINT       REFERENCES credentials_ssh_keys(id) ON DELETE RESTRICT,
    username            VARCHAR(128) NOT NULL DEFAULT '',
    token_enc           BYTEA,
    host_key_fingerprint VARCHAR(128),
    last_checked_at     TIMESTAMPTZ,
    last_check_ok       BOOLEAN,
    last_check_error    TEXT         NOT NULL DEFAULT '',
    created_by_user_id  BIGINT       REFERENCES users(id) ON DELETE SET NULL,
    created_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at          TIMESTAMPTZ,
    CONSTRAINT docker_git_repos_auth_shape CHECK (
        deleted_at IS NOT NULL OR
        (auth_type = 'none' AND ssh_key_id IS NULL AND token_enc IS NULL) OR
        (auth_type = 'ssh_key' AND ssh_key_id IS NOT NULL AND token_enc IS NULL) OR
        (auth_type = 'token' AND ssh_key_id IS NULL AND token_enc IS NOT NULL)
    )
);

CREATE UNIQUE INDEX docker_git_repos_name_unique
    ON docker_git_repos(name) WHERE deleted_at IS NULL;
CREATE INDEX docker_git_repos_ssh_key_id_idx
    ON docker_git_repos(ssh_key_id) WHERE deleted_at IS NULL AND ssh_key_id IS NOT NULL;

CREATE TABLE docker_compose_apps (
    id                         BIGSERIAL    PRIMARY KEY,
    name                       VARCHAR(128) NOT NULL,
    description                TEXT         NOT NULL DEFAULT '',
    repo_id                    BIGINT       NOT NULL REFERENCES docker_git_repos(id) ON DELETE RESTRICT,
    branch                     VARCHAR(255) NOT NULL,
    path                       VARCHAR(512) NOT NULL DEFAULT '.',
    host_id                    BIGINT       NOT NULL REFERENCES docker_hosts(id) ON DELETE RESTRICT,
    project_name               VARCHAR(63)  NOT NULL,
    env_enc                    BYTEA,
    env_keys                   TEXT[]       NOT NULL DEFAULT '{}',
    env_revision               INTEGER      NOT NULL DEFAULT 0,
    last_deployed_sha          VARCHAR(64)  NOT NULL DEFAULT '',
    last_deployed_env_revision INTEGER,
    last_deploy_status         VARCHAR(16)  NOT NULL DEFAULT '',
    runtime_state              VARCHAR(16)  NOT NULL DEFAULT 'not_deployed',
    ever_deployed              BOOLEAN      NOT NULL DEFAULT FALSE,
    deployed_repo_id           BIGINT,
    deployed_branch            VARCHAR(255),
    deployed_path              VARCHAR(512),
    created_by_user_id         BIGINT       REFERENCES users(id) ON DELETE SET NULL,
    created_at                 TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    updated_at                 TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    deleted_at                 TIMESTAMPTZ,
    CONSTRAINT docker_compose_apps_runtime_state CHECK (runtime_state IN ('not_deployed', 'deployed', 'stopped')),
    CONSTRAINT docker_compose_apps_project_name CHECK (project_name ~ '^[a-z0-9][a-z0-9_-]*$')
);

CREATE UNIQUE INDEX docker_compose_apps_name_unique
    ON docker_compose_apps(name) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX docker_compose_apps_host_project_unique
    ON docker_compose_apps(host_id, project_name) WHERE deleted_at IS NULL;
CREATE INDEX docker_compose_apps_repo_id_idx
    ON docker_compose_apps(repo_id) WHERE deleted_at IS NULL;

CREATE TABLE docker_compose_deployments (
    id             BIGSERIAL    PRIMARY KEY,
    app_id         BIGINT       NOT NULL REFERENCES docker_compose_apps(id) ON DELETE CASCADE,
    action         VARCHAR(16)  NOT NULL,
    commit_sha     VARCHAR(64)  NOT NULL DEFAULT '',
    remove_volumes BOOLEAN      NOT NULL DEFAULT FALSE,
    status         VARCHAR(16)  NOT NULL,
    services       JSONB        NOT NULL DEFAULT '{}',
    volumes        JSONB        NOT NULL DEFAULT '[]',
    manifest       JSONB        NOT NULL DEFAULT '[]',
    output         TEXT         NOT NULL DEFAULT '',
    error          TEXT         NOT NULL DEFAULT '',
    actor_user_id  BIGINT       REFERENCES users(id) ON DELETE SET NULL,
    created_at     TIMESTAMPTZ  NOT NULL DEFAULT NOW(),
    started_at     TIMESTAMPTZ,
    finished_at    TIMESTAMPTZ,
    CONSTRAINT docker_compose_deployments_action CHECK (action IN ('up', 'pull', 'down')),
    CONSTRAINT docker_compose_deployments_status CHECK (status IN ('pending', 'running', 'succeeded', 'failed'))
);

CREATE UNIQUE INDEX docker_compose_deployments_active_unique
    ON docker_compose_deployments(app_id) WHERE status IN ('pending', 'running');
CREATE INDEX docker_compose_deployments_app_created_idx
    ON docker_compose_deployments(app_id, created_at DESC);

-- +goose Down
DROP TABLE docker_compose_deployments;
DROP TABLE docker_compose_apps;
DROP TABLE docker_git_repos;
ALTER TABLE docker_hosts DROP COLUMN compose_root;
ALTER TABLE docker_hosts DROP COLUMN host_key_fingerprint;
