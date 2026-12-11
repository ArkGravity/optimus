# 安装 Optimus

[English](installation.md) · [文档索引](README.md)

Optimus 支持 Linux amd64 与 arm64。可使用 **Docker Compose**（自带 PostgreSQL）或 **原生二进制**（连接已有的 PostgreSQL 17），均无需 Go、Bun 或源码。已在运行？请看 [升级说明](operations/recovery.md#upgrade-a-release)。

从 [GitHub Releases](https://github.com/ArkGravity/optimus/releases) 选择最新版本：

```bash
VERSION=v0.1.5
```

## 下载与校验

每个版本有六个附件：`optimus_<version>_linux_amd64.tar.gz` 和 `_linux_arm64.tar.gz`（二进制）、`optimus_<version>_deploy.tar.gz`（Compose 部署包）、`INSTALL.md`、`IMAGES.txt`（镜像摘要）和 `SHA256SUMS`。

```bash
BASE=https://github.com/ArkGravity/optimus/releases/download/$VERSION
curl -fLO $BASE/optimus_${VERSION}_deploy.tar.gz   # 或 optimus_${VERSION}_linux_amd64.tar.gz
curl -fLO $BASE/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
```

## Docker Compose

```bash
tar -xzf optimus_${VERSION}_deploy.tar.gz
cp .env.example .env && chmod 600 .env
openssl rand -hex 32                                       # 数据库密码
openssl rand -base64 48                                    # JWT 密钥
docker run --rm ghcr.io/arkgravity/optimus:$VERSION vault-keygen   # vault 密钥
```

编辑 `.env`：

- `COMPOSE_PROJECT_NAME=optimus-prod`、`IMAGE_REPOSITORY=ghcr.io/arkgravity`（或 `docker.io/logic3579`）、`OPTIMUS_VERSION=v0.1.5`（所选版本）。
- `POSTGRES_PASSWORD` 填数据库密码，`OPTIMUS_DATABASE_DSN` 使用相同的用户、密码和库名（主机为 `postgres`）。
- `OPTIMUS_JWT_SECRET` 填 JWT 密钥。
- `OPTIMUS_VAULT_MASTER_KEY` 填 vault 密钥。**务必备份且不要更换**，否则已保存的凭据无法解密。
- 保持 `HTTP_BIND=127.0.0.1` 和 `POSTGRES_BIND=127.0.0.1`。远程访问请使用 TLS 反向代理，并将 `OPTIMUS_SERVER_TRUSTED_PROXIES` 设为代理的 IP/CIDR。

其他配置见 [配置参考](operations/configuration.md)。然后启动：

```bash
docker compose pull
docker compose up -d --no-build
docker compose ps -a              # postgres/optimus 健康，migrate/seed 以 0 退出
docker compose logs seed          # 初始管理员密码，仅打印一次
curl -fsS http://127.0.0.1:8080/api/v1/health
```

Compose 会等待 PostgreSQL 就绪，依次执行 `migrate`、`seed`，再启动 Optimus。

## 原生 Linux 二进制

压缩包包含 `optimus`、`configs/config.yaml`、`LICENSE` 和 `INSTALL.md`，UI 与迁移已内嵌。需安装发行版的 CA 证书，二进制才能访问云平台和 Kubernetes 的 HTTPS 地址。先创建空的 PostgreSQL 17 数据库和用户：

```bash
tar -xzf optimus_${VERSION}_linux_amd64.tar.gz
export OPTIMUS_DATABASE_DSN='host=127.0.0.1 port=5432 user=optimus password=CHANGE_ME dbname=optimus sslmode=disable'
export OPTIMUS_JWT_SECRET="$(openssl rand -base64 48)"
export OPTIMUS_VAULT_MASTER_KEY="$(./optimus vault-keygen)"
export OPTIMUS_SERVER_HOST=127.0.0.1
./optimus migrate -config configs/config.yaml -dir up
./optimus seed -config configs/config.yaml      # 仅打印一次管理员密码
./optimus server -config configs/config.yaml
```

JWT 密钥和 vault 密钥需持久保存（例如放在服务管理器受保护的环境配置中），每次启动使用相同的值。二进制不读取 `.env`。

## 登录与接入

打开 `http://127.0.0.1:8080`（或你的 HTTPS 地址），以 `admin`（`OPTIMUS_BOOTSTRAP_ADMIN_USERNAME`）和 seed 输出的密码登录。请存入密码管理器：再次执行 seed 不会重新打印或重置密码。

1. **云资产：** 创建 Cloud Key（AWS/阿里云 AK/SK 或 GCP Service Account JSON），再创建 Cloud Account，选择云平台、区域，GCP 需填写目标 Project ID。执行 **Sync** 并在 **Sync Runs** 查看结果。只授予只读权限，见 [AWS](../scripts/p4-smoke.md) 与 [多云](../scripts/p4-multicloud-smoke.md) 检查单；同步报错见 [故障排查](operations/troubleshooting.md)。
2. **Kubernetes：** 保存 kubeconfig（不支持 `exec`/`auth-provider` 插件）或 [原生 GKE 凭据](operations/gke.md)，添加集群后在 Kubernetes 页面选择。
3. **Docker：** 添加 [SSH 方式的 Docker 主机](operations/docker.md)。

备份数据库时须同时保存 vault 密钥和配置，见 [升级、备份与恢复](operations/recovery.md)。
