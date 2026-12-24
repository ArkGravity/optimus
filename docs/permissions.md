# Permissions Registry

Auto-generated from `internal/infra/permissions/codes.go`. Run `make dump-perms` to refresh. CI fails if this is stale.

## apps

| Code | Name (i18n) | Description |
|---|---|---|
| `apps:application:delete` | `perm.apps.application.delete` | Delete applications |
| `apps:application:read` | `perm.apps.application.read` | Read applications |
| `apps:application:write` | `perm.apps.application.write` | Create/update applications |
| `apps:release:install` | `perm.apps.release.install` | Install a helm release |
| `apps:release:rollback` | `perm.apps.release.rollback` | Rollback a helm release |
| `apps:release:uninstall` | `perm.apps.release.uninstall` | Uninstall a helm release |
| `apps:release:upgrade` | `perm.apps.release.upgrade` | Upgrade a helm release |
| `apps:repo:delete` | `perm.apps.repo.delete` | Delete chart repositories |
| `apps:repo:read` | `perm.apps.repo.read` | Read chart repositories |
| `apps:repo:write` | `perm.apps.repo.write` | Create/update chart repositories |

## assets

| Code | Name (i18n) | Description |
|---|---|---|
| `assets:account:delete` | `perm.assets.account.delete` | Delete cloud accounts |
| `assets:account:read` | `perm.assets.account.read` | Read cloud accounts |
| `assets:account:write` | `perm.assets.account.write` | Create/update cloud accounts and trigger manual syncs |
| `assets:resource:read` | `perm.assets.resource.read` | Read cloud resources |
| `assets:sync:read` | `perm.assets.sync.read` | Read asset sync runs |

## credentials

| Code | Name (i18n) | Description |
|---|---|---|
| `credentials:cloud_key:delete` | `perm.credentials.cloud_key.delete` | Delete cloud keys |
| `credentials:cloud_key:read` | `perm.credentials.cloud_key.read` | Read cloud keys |
| `credentials:cloud_key:use` | `perm.credentials.cloud_key.use` | Use cloud keys |
| `credentials:cloud_key:write` | `perm.credentials.cloud_key.write` | Create/update cloud keys |
| `credentials:git_repo:delete` | `perm.credentials.git_repo.delete` | Delete Git repositories |
| `credentials:git_repo:read` | `perm.credentials.git_repo.read` | Read Git repositories |
| `credentials:git_repo:use` | `perm.credentials.git_repo.use` | Use Git repositories |
| `credentials:git_repo:write` | `perm.credentials.git_repo.write` | Create/update/test Git repositories |
| `credentials:kubeconfig:delete` | `perm.credentials.kubeconfig.delete` | Delete kubeconfigs |
| `credentials:kubeconfig:read` | `perm.credentials.kubeconfig.read` | Read kubeconfigs |
| `credentials:kubeconfig:use` | `perm.credentials.kubeconfig.use` | Use kubeconfigs |
| `credentials:kubeconfig:write` | `perm.credentials.kubeconfig.write` | Create/update kubeconfigs |
| `credentials:ssh_key:delete` | `perm.credentials.ssh_key.delete` | Delete SSH credentials |
| `credentials:ssh_key:read` | `perm.credentials.ssh_key.read` | Read SSH credentials |
| `credentials:ssh_key:use` | `perm.credentials.ssh_key.use` | Use SSH credentials |
| `credentials:ssh_key:write` | `perm.credentials.ssh_key.write` | Create/update SSH credentials |

## docker

| Code | Name (i18n) | Description |
|---|---|---|
| `docker:compose:deploy` | `perm.docker.compose.deploy` | Deploy, pull and stop Docker compose applications |
| `docker:compose:read` | `perm.docker.compose.read` | Read Docker compose applications and deployments |
| `docker:compose:write` | `perm.docker.compose.write` | Manage Docker compose applications and environment |
| `docker:environment:read` | `perm.docker.environment.read` | Read Docker hosts, images and containers |
| `docker:environment:write` | `perm.docker.environment.write` | Manage Docker hosts, images and containers |

## k8s

| Code | Name (i18n) | Description |
|---|---|---|
| `k8s:cluster:read` | `perm.k8s.cluster.read` | Read clusters |
| `k8s:cluster:write` | `perm.k8s.cluster.write` | Create/update/delete clusters |
| `k8s:cluster_resource:read` | `perm.k8s.cluster_resource.read` | Read namespaces, nodes, and events |
| `k8s:config:read` | `perm.k8s.config.read` | Read configmaps |
| `k8s:log:read` | `perm.k8s.log.read` | Stream pod logs |
| `k8s:network:read` | `perm.k8s.network.read` | Read services and ingresses |
| `k8s:secret:read` | `perm.k8s.secret.read` | Read secret metadata and keys |
| `k8s:secret:reveal` | `perm.k8s.secret.reveal` | Decode secret data values |
| `k8s:storage:read` | `perm.k8s.storage.read` | Read persistent volumes, claims and storage classes |
| `k8s:workload:read` | `perm.k8s.workload.read` | Read workload resources |

## system

| Code | Name (i18n) | Description |
|---|---|---|
| `system:audit:read` | `perm.system.audit.read` | Read audit logs |
| `system:data_policy:delete` | `perm.system.data_policy.delete` | Delete asset data policies |
| `system:data_policy:read` | `perm.system.data_policy.read` | Read asset data policies |
| `system:data_policy:write` | `perm.system.data_policy.write` | Create/update asset data policies |
| `system:menu:delete` | `perm.system.menu.delete` | Delete menus |
| `system:menu:read` | `perm.system.menu.read` | Read menus |
| `system:menu:write` | `perm.system.menu.write` | Create/update menus |
| `system:permission:read` | `perm.system.permission.read` | Read permission registry |
| `system:role:delete` | `perm.system.role.delete` | Delete roles |
| `system:role:read` | `perm.system.role.read` | Read roles |
| `system:role:write` | `perm.system.role.write` | Create/update roles and bind permissions |
| `system:user:delete` | `perm.system.user.delete` | Delete users |
| `system:user:read` | `perm.system.user.read` | Read users |
| `system:user:reset_pass` | `perm.system.user.reset_pass` | Reset user password as admin |
| `system:user:write` | `perm.system.user.write` | Create/update users |
| `system:user_group:delete` | `perm.system.user_group.delete` | Delete user groups |
| `system:user_group:read` | `perm.system.user_group.read` | Read user groups and members |
| `system:user_group:write` | `perm.system.user_group.write` | Create/update user groups and set members |

