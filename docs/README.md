# Documentation

## Use and operate

- [Installation](installation.md) · [中文安装指南](installation_zh.md): Docker Compose or Linux binary, first sign-in, first connection.
- [Configuration](operations/configuration.md): YAML keys, `OPTIMUS_*` environment variables and defaults.
- [Upgrade, backup and recovery](operations/recovery.md): version upgrades, migration heads, vault key and passwords.
- [Troubleshooting](operations/troubleshooting.md): sync error codes and common deployment issues.
- [Native GKE connections](operations/gke.md) · [Docker hosts over SSH](operations/docker.md)
- [Changelog](../CHANGELOG.md) and [release notes](releases/); downloads on [GitHub Releases](https://github.com/ArkGravity/optimus/releases).
- [Security reporting](../SECURITY.md)

Manual validation checklists (including cloud provider permissions): [inventory](testing/inventory.md), [Helm applications](testing/applications.md), [Docker Compose](testing/docker-compose.md). Use disposable resources and never publish credentials or provider payloads.

## Develop

- [Developer setup and commands](development/getting-started.md)
- [Continuous integration and registries](development/ci.md)
- [Versioned release process](development/releases.md)
- [Contributing](../CONTRIBUTING.md) · [Project operating contract](../AGENTS.md)

## Reference

- [API specification](api/swagger.json) (`make swag`; also served at `/swagger/index.html`)
- [Permission catalog](permissions.md) (`make dump-perms`, from `internal/infra/permissions/codes.go`)
- [Workspace navigation and retained page state](workspace-tabs.md)
- [Brand mark](branding.md)
- [Release `INSTALL.md` template](releases/INSTALL.md) (`@VERSION@` is substituted during packaging)

## History

- [Project history](history.md): monorepo merge, path mapping for old documents, migration renumbering and acceptance records.
- [Specifications](superpowers/specs/) and [plans](superpowers/plans/), named `YYYY-MM-DD-<topic>`, record design decisions. They describe the state at the time they were written; the guides above describe the current product.
