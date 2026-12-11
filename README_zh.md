<p align="center"><img src="web/public/optimus-logo.png" width="96" alt="Optimus logo"></p>

# Optimus

[![CI](https://github.com/ArkGravity/optimus/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/ArkGravity/optimus/actions/workflows/ci.yml)
[版本发布](https://github.com/ArkGravity/optimus/releases) · [English](README.md) · [文档](docs/README.md)

Optimus 是可自托管的基础设施控制台，把访问控制、加密凭据库、Kubernetes 查看、Helm 应用、Docker 主机和多云资产集中到一个界面。Web UI 与 API 内嵌在同一个 Go 二进制中，使用 PostgreSQL 17。

> 中文文档仅覆盖概览与安装，如有出入以英文版为准。

## 功能

- 用户、角色、菜单、权限管理，RBAC 与审计日志。
- 使用 AES-256-GCM 加密保存 kubeconfig、SSH 密钥和云凭据。
- 只读查看 Kubernetes 资源与 Pod 日志，支持原生 GKE 认证。
- 管理 Helm 应用与发布。
- 通过 SSH 管理 Docker 主机的镜像与容器。
- 只读采集 AWS、阿里云、GCP 资产（实例、VPC/子网、防火墙、数据库）。
- 简体中文与英语界面，支持浅色、深色和跟随系统主题。

## 快速开始

1. 使用 Docker Compose 或 Linux 二进制安装，见 [安装指南](docs/installation_zh.md)。
2. 打开 `http://127.0.0.1:8080`，用户名 `admin`，密码由 `seed` 仅打印一次（`docker compose logs seed`）。
3. 添加 **Cloud Key** 和 **Cloud Account** 后执行 **Sync**；或保存 kubeconfig 并添加集群。

备份数据库时必须同时保存对应的 vault 密钥，否则已保存的凭据无法解密。

## 文档

- [安装指南](docs/installation_zh.md) · [配置参考](docs/operations/configuration.md) · [升级与恢复](docs/operations/recovery.md) · [故障排查](docs/operations/troubleshooting.md)
- [文档索引](docs/README.md) · [更新日志](CHANGELOG.md) · [API 规范](docs/api/swagger.json)
- [开发环境](docs/development/getting-started.md) · [贡献指南](CONTRIBUTING.md) · [安全报告](SECURITY.md)

技术栈：Go 1.25、Vue 3、TypeScript、Ant Design Vue、Bun。

## 许可证

[MIT](LICENSE)。Copyright © 2026 ArkGravity contributors.
