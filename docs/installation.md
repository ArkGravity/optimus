# Install Optimus

[中文](installation_zh.md) · [Documentation](README.md)

Optimus runs on Linux amd64 or arm64. Use **Docker Compose** (bundled PostgreSQL) or the **native binary** with an existing PostgreSQL 17. Neither needs Go, Bun or a source checkout. Already running Optimus? See [upgrade](operations/recovery.md#upgrade-a-release).

Pick the latest version from [GitHub Releases](https://github.com/ArkGravity/optimus/releases) and use it below:

```bash
VERSION=v0.1.5
```

## Download and verify

Each release has six attachments: `optimus_<version>_linux_amd64.tar.gz` and `_linux_arm64.tar.gz` (binary), `optimus_<version>_deploy.tar.gz` (Compose stack), `INSTALL.md`, `IMAGES.txt` (image digests) and `SHA256SUMS`.

```bash
BASE=https://github.com/ArkGravity/optimus/releases/download/$VERSION
curl -fLO $BASE/optimus_${VERSION}_deploy.tar.gz   # or optimus_${VERSION}_linux_amd64.tar.gz
curl -fLO $BASE/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
```

## Docker Compose

```bash
tar -xzf optimus_${VERSION}_deploy.tar.gz
cp .env.example .env && chmod 600 .env
openssl rand -hex 32                                       # database password
openssl rand -base64 48                                    # JWT secret
docker run --rm ghcr.io/arkgravity/optimus:$VERSION vault-keygen   # vault key
```

Edit `.env`:

- `COMPOSE_PROJECT_NAME=optimus-prod`, `IMAGE_REPOSITORY=ghcr.io/arkgravity` (or `docker.io/logic3579`), `OPTIMUS_VERSION=v0.1.5` (the version you chose).
- `POSTGRES_PASSWORD`: the database password; use the same user, password and database in `OPTIMUS_DATABASE_DSN` (host `postgres`).
- `OPTIMUS_JWT_SECRET`: the JWT secret.
- `OPTIMUS_VAULT_MASTER_KEY`: the vault key. **Back it up and never change it**; without it stored credentials cannot be decrypted.
- Keep `HTTP_BIND=127.0.0.1` and `POSTGRES_BIND=127.0.0.1`. For remote users, put a TLS reverse proxy in front and set `OPTIMUS_SERVER_TRUSTED_PROXIES` to its IP/CIDR.

Other settings are described in [configuration](operations/configuration.md). Then start:

```bash
docker compose pull
docker compose up -d --no-build
docker compose ps -a              # postgres/optimus healthy, migrate/seed exited 0
docker compose logs seed          # initial administrator password, printed once
curl -fsS http://127.0.0.1:8080/api/v1/health
```

Compose waits for PostgreSQL, runs `migrate` and `seed`, then starts Optimus.

## Native Linux binary

The archive contains `optimus`, `configs/config.yaml`, `LICENSE` and `INSTALL.md`; the UI and migrations are embedded. Install your distribution's CA certificates so the binary can reach cloud and Kubernetes HTTPS endpoints. Create an empty PostgreSQL 17 database and user, then:

```bash
tar -xzf optimus_${VERSION}_linux_amd64.tar.gz
export OPTIMUS_DATABASE_DSN='host=127.0.0.1 port=5432 user=optimus password=CHANGE_ME dbname=optimus sslmode=disable'
export OPTIMUS_JWT_SECRET="$(openssl rand -base64 48)"
export OPTIMUS_VAULT_MASTER_KEY="$(./optimus vault-keygen)"
export OPTIMUS_SERVER_HOST=127.0.0.1
./optimus migrate -config configs/config.yaml -dir up
./optimus seed -config configs/config.yaml      # prints the administrator password once
./optimus server -config configs/config.yaml
```

Persist the JWT secret and vault key (for example in your service manager's protected environment) and reuse them on every start. The binary does not read `.env`.

## Sign in and connect

Open `http://127.0.0.1:8080` (or your HTTPS address) and sign in as `admin` (`OPTIMUS_BOOTSTRAP_ADMIN_USERNAME`) with the password from `seed`. Store it in a password manager: rerunning `seed` does not print or reset it.

1. **Cloud inventory:** create a Cloud Key (AWS/Aliyun AK/SK or GCP Service Account JSON), then a Cloud Account with its provider, regions and, for GCP, the target Project ID. Run **Sync** and check **Sync Runs**. Grant read-only permissions only; see the [AWS](../scripts/p4-smoke.md) and [multi-cloud](../scripts/p4-multicloud-smoke.md) checklists, and [troubleshooting](operations/troubleshooting.md) for sync errors.
2. **Kubernetes:** store a kubeconfig (no `exec`/`auth-provider` plugins) or a [native GKE credential](operations/gke.md), add a cluster, and select it on Kubernetes pages.
3. **Docker:** add a [Docker host over SSH](operations/docker.md).

Back up the database together with its vault key and configuration; see [upgrade, backup and recovery](operations/recovery.md).
