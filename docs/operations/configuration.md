# Configuration

Optimus reads a YAML file (`-config`, default `configs/config.yaml`). Every key can be overridden by an environment variable: prefix `OPTIMUS_`, upper-case, dots become underscores (`assets.sync_cron` → `OPTIMUS_ASSETS_SYNC_CRON`). Durations use Go syntax (`30s`, `15m`, `168h`); lists are comma-separated (`OPTIMUS_CORS_ALLOWED_ORIGINS=https://a.example.com,https://b.example.com`).

The native binary does **not** read `.env`; only Docker Compose uses it, to fill in the container environment. Values shipped in `configs/config.yaml` and `.env.example` are local development defaults. Replace the JWT secret, vault key and database password everywhere else.

## Required secrets

| Key | Environment variable | Notes |
| --- | --- | --- |
| `database.dsn` | `OPTIMUS_DATABASE_DSN` | PostgreSQL 17. In Compose the host is `postgres`. |
| `jwt.secret` | `OPTIMUS_JWT_SECRET` | At least 32 bytes, or the server refuses to start. `openssl rand -base64 48` |
| `vault.master_key` | `OPTIMUS_VAULT_MASTER_KEY` | Base64 of 32 bytes from `optimus vault-keygen`. Generate once; see [recovery](recovery.md#secrets-and-passwords). |
| `vault.master_key_file` | `OPTIMUS_VAULT_MASTER_KEY_FILE` | Alternative to the inline key; set `vault.master_key: ""` when used. |

## Server and access

| Key | Default | Notes |
| --- | --- | --- |
| `server.host` / `server.port` | `0.0.0.0` / `8080` | UI at `/`, API at `/api/v1`, Swagger at `/swagger/index.html`. |
| `server.trusted_proxies` | empty | IPs/CIDRs of your TLS reverse proxy. Empty ignores `X-Forwarded-For`; never trust all. |
| `server.web_dir` | empty | Serve the UI from disk instead of the embedded build. |
| `server.read_timeout` / `write_timeout` / `shutdown_timeout` | `15s` / `15s` / `20s` | |
| `cors.allowed_origins` | `http://localhost:5173` | Only for extra browser origins; the embedded UI is same-origin. |
| `jwt.access_ttl` / `jwt.refresh_ttl` | `15m` / `168h` | Refresh tokens rotate; replay is rejected. |
| `auth.login_rate_limit.*` | 5 per IP, 5 per username per `1m`, block `1m` | |
| `bootstrap.admin_username` / `admin_email` | `admin` / `admin@example.com` | Used by `seed` when creating the first administrator. |
| `log.level` / `log.format` | `info` / `json` | |
| `database.max_open_conns` / `max_idle_conns` / `conn_max_lifetime` | `25` / `5` / `1h` | |

Compose additionally uses `COMPOSE_PROJECT_NAME`, `IMAGE_REPOSITORY`, `OPTIMUS_VERSION`, `HTTP_BIND`/`HTTP_PORT` and `POSTGRES_BIND`/`POSTGRES_PORT`/`POSTGRES_PASSWORD`; see `.env.example`.

## Inventory sync

| Key | YAML default | Compose default | Notes |
| --- | --- | --- | --- |
| `assets.sync_cron` | `*/15 * * * *` | same | Standard five-field cron, evaluated in **UTC**. `0 */12 * * *` runs at 00:00 and 12:00 UTC. |
| `assets.sync_startup_delay` | `30s` | same | Delay before the scheduler starts. |
| `assets.sync_run_retention_days` | `90` | `30` | Sync-run history retention. Set explicitly if you need consistency. |
| `assets.request_timeout` | `30s` | same | Per-request timeout for Aliyun and GCP. |
| `assets.aws_request_timeout` | `30s` | same | Independent per-request timeout for AWS. |
| `assets.sync_timeout` | `15m` | same | Ceiling for one account's whole sync; each unit is still capped at 15m. |
| `assets.change_retention_days` | `180` | same | Change-record retention by `recorded_at`, `0..36500`; `0` disables pruning. Pruned daily at 03:30 UTC, independent of sync-run retention. |
| `assets.change_records_enabled` | `true` | same | Kill switch for change records. It disables history only; fencing, completeness, settlement and scope checks stay on, and each affected unit records a gap. |

Timeouts must be positive; invalid values fail startup, as does a `change_retention_days` outside `0..36500`. Startup also fails unless `sync_run_retention_days` × 24h exceeds 2 × `sync_timeout` (whole rounds are pruned by their newest run, so retention must outlast two round timeouts; the default 15m timeout needs at least 1 day). Manual sync returns immediately and runs in the background.

Cloud access always uses the credential selected on the Cloud Account; ambient cloud credentials are never used. For GCP, `GOOGLE_API_USE_CLIENT_CERTIFICATE` must be unset or `false`, otherwise configuration fails.
