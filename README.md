<p align="center"><img src="web/public/optimus-logo.png" width="96" alt="Optimus logo"></p>

# Optimus

[![CI](https://github.com/ArkGravity/optimus/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ArkGravity/optimus/actions/workflows/ci.yml)
[Releases](https://github.com/ArkGravity/optimus/releases) · [简体中文](README_zh.md) · [Documentation](docs/README.md)

Optimus is a self-hosted infrastructure console: access control, an encrypted credential vault, Kubernetes inspection, Helm applications, Docker hosts and multi-cloud inventory in one place. The web UI and API ship together in one Go binary, backed by PostgreSQL 17.

## Features

- Users, roles, menus and permissions with RBAC and audit logs.
- Kubeconfigs, SSH keys, cloud keys and Git repositories in an AES-256-GCM encrypted vault.
- Read-only Kubernetes inspection, including Pod logs and native GKE authentication.
- Helm application and release management.
- Docker hosts over SSH: image and container operations, and GitOps Docker Compose applications.
- Read-only inventory from AWS, Aliyun and GCP (instances, VPCs/subnets, firewalls, databases).
- English and Simplified Chinese UI with light, dark and system themes.

## Quick start

1. Install with Docker Compose or the Linux binary: see the [installation guide](docs/installation.md).
2. Open `http://127.0.0.1:8080` and sign in as `admin` with the password printed once by `seed` (`docker compose logs seed`).
3. Add a **Cloud Key** and a **Cloud Account**, then run **Sync**; or store a kubeconfig and add a cluster.

Back up the database together with its vault key: without the key, stored credentials cannot be decrypted.

## Documentation

- [Installation](docs/installation.md) · [Configuration](docs/operations/configuration.md) · [Upgrade and recovery](docs/operations/recovery.md) · [Troubleshooting](docs/operations/troubleshooting.md)
- [Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [API specification](docs/api/swagger.json)
- [Developer setup](docs/development/getting-started.md) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

Built with Go 1.25, Vue 3, TypeScript, Ant Design Vue and Bun.

## License

[MIT](LICENSE). Copyright © 2026 ArkGravity contributors.
