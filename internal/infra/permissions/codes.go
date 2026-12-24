package permissions

// Permission describes a permission code registered at startup.
type Permission struct {
	Code        string
	Name        string // i18n key
	Category    string
	Description string
}

const (
	// Inventory (cloud assets)
	PermAssetsAccountRead   = "assets:account:read"
	PermAssetsAccountWrite  = "assets:account:write" // create / update / manual-sync trigger
	PermAssetsAccountDelete = "assets:account:delete"
	PermAssetsResourceRead  = "assets:resource:read" // covers instance, vpc, subnet, database
	PermAssetsSyncRead      = "assets:sync:read"
)

// All registered permission codes. Future phases append to this list.
var All = []Permission{
	// system: user
	{Code: "system:user:read", Name: "perm.system.user.read", Category: "system", Description: "Read users"},
	{Code: "system:user:write", Name: "perm.system.user.write", Category: "system", Description: "Create/update users"},
	{Code: "system:user:delete", Name: "perm.system.user.delete", Category: "system", Description: "Delete users"},
	{Code: "system:user:reset_pass", Name: "perm.system.user.reset_pass", Category: "system", Description: "Reset user password as admin"},

	// system: role
	{Code: "system:role:read", Name: "perm.system.role.read", Category: "system", Description: "Read roles"},
	{Code: "system:role:write", Name: "perm.system.role.write", Category: "system", Description: "Create/update roles and bind permissions"},
	{Code: "system:role:delete", Name: "perm.system.role.delete", Category: "system", Description: "Delete roles"},

	// system: permission
	{Code: "system:permission:read", Name: "perm.system.permission.read", Category: "system", Description: "Read permission registry"},

	// system: menu
	{Code: "system:menu:read", Name: "perm.system.menu.read", Category: "system", Description: "Read menus"},
	{Code: "system:menu:write", Name: "perm.system.menu.write", Category: "system", Description: "Create/update menus"},
	{Code: "system:menu:delete", Name: "perm.system.menu.delete", Category: "system", Description: "Delete menus"},

	// system: user_group
	{Code: "system:user_group:read", Name: "perm.system.user_group.read", Category: "system", Description: "Read user groups and members"},
	{Code: "system:user_group:write", Name: "perm.system.user_group.write", Category: "system", Description: "Create/update user groups and set members"},
	{Code: "system:user_group:delete", Name: "perm.system.user_group.delete", Category: "system", Description: "Delete user groups"},

	// system: data_policy
	{Code: "system:data_policy:read", Name: "perm.system.data_policy.read", Category: "system", Description: "Read asset data policies"},
	{Code: "system:data_policy:write", Name: "perm.system.data_policy.write", Category: "system", Description: "Create/update asset data policies"},
	{Code: "system:data_policy:delete", Name: "perm.system.data_policy.delete", Category: "system", Description: "Delete asset data policies"},

	// system: audit
	{Code: "system:audit:read", Name: "perm.system.audit.read", Category: "system", Description: "Read audit logs"},

	// credentials: ssh_key
	{Code: "credentials:ssh_key:read", Name: "perm.credentials.ssh_key.read", Category: "credentials", Description: "Read SSH credentials"},
	{Code: "credentials:ssh_key:write", Name: "perm.credentials.ssh_key.write", Category: "credentials", Description: "Create/update SSH credentials"},
	{Code: "credentials:ssh_key:delete", Name: "perm.credentials.ssh_key.delete", Category: "credentials", Description: "Delete SSH credentials"},
	{Code: "credentials:ssh_key:use", Name: "perm.credentials.ssh_key.use", Category: "credentials", Description: "Use SSH credentials"},

	// credentials: kubeconfig
	{Code: "credentials:kubeconfig:read", Name: "perm.credentials.kubeconfig.read", Category: "credentials", Description: "Read kubeconfigs"},
	{Code: "credentials:kubeconfig:write", Name: "perm.credentials.kubeconfig.write", Category: "credentials", Description: "Create/update kubeconfigs"},
	{Code: "credentials:kubeconfig:delete", Name: "perm.credentials.kubeconfig.delete", Category: "credentials", Description: "Delete kubeconfigs"},
	{Code: "credentials:kubeconfig:use", Name: "perm.credentials.kubeconfig.use", Category: "credentials", Description: "Use kubeconfigs"},

	// credentials: cloud_key
	{Code: "credentials:cloud_key:read", Name: "perm.credentials.cloud_key.read", Category: "credentials", Description: "Read cloud keys"},
	{Code: "credentials:cloud_key:write", Name: "perm.credentials.cloud_key.write", Category: "credentials", Description: "Create/update cloud keys"},
	{Code: "credentials:cloud_key:delete", Name: "perm.credentials.cloud_key.delete", Category: "credentials", Description: "Delete cloud keys"},
	{Code: "credentials:cloud_key:use", Name: "perm.credentials.cloud_key.use", Category: "credentials", Description: "Use cloud keys"},

	// credentials: git_repo
	{Code: "credentials:git_repo:read", Name: "perm.credentials.git_repo.read", Category: "credentials", Description: "Read Git repositories"},
	{Code: "credentials:git_repo:write", Name: "perm.credentials.git_repo.write", Category: "credentials", Description: "Create/update/test Git repositories"},
	{Code: "credentials:git_repo:delete", Name: "perm.credentials.git_repo.delete", Category: "credentials", Description: "Delete Git repositories"},
	{Code: "credentials:git_repo:use", Name: "perm.credentials.git_repo.use", Category: "credentials", Description: "Use Git repositories"},

	// credentials: http

	// Kubernetes
	{Code: "docker:environment:read", Name: "perm.docker.environment.read", Category: "docker", Description: "Read Docker hosts, images and containers"},
	{Code: "docker:environment:write", Name: "perm.docker.environment.write", Category: "docker", Description: "Manage Docker hosts, images and containers"},
	{Code: "docker:compose:read", Name: "perm.docker.compose.read", Category: "docker", Description: "Read Docker compose applications and deployments"},
	{Code: "docker:compose:write", Name: "perm.docker.compose.write", Category: "docker", Description: "Manage Docker compose applications and environment"},
	{Code: "docker:compose:deploy", Name: "perm.docker.compose.deploy", Category: "docker", Description: "Deploy, pull and stop Docker compose applications"},
	{Code: "k8s:storage:read", Name: "perm.k8s.storage.read", Category: "k8s", Description: "Read persistent volumes, claims and storage classes"},
	{Code: "k8s:cluster:read", Name: "perm.k8s.cluster.read", Category: "k8s", Description: "Read clusters"},
	{Code: "k8s:cluster:write", Name: "perm.k8s.cluster.write", Category: "k8s", Description: "Create/update/delete clusters"},
	{Code: "k8s:workload:read", Name: "perm.k8s.workload.read", Category: "k8s", Description: "Read workload resources"},
	{Code: "k8s:network:read", Name: "perm.k8s.network.read", Category: "k8s", Description: "Read services and ingresses"},
	{Code: "k8s:config:read", Name: "perm.k8s.config.read", Category: "k8s", Description: "Read configmaps"},
	{Code: "k8s:secret:read", Name: "perm.k8s.secret.read", Category: "k8s", Description: "Read secret metadata and keys"},
	{Code: "k8s:secret:reveal", Name: "perm.k8s.secret.reveal", Category: "k8s", Description: "Decode secret data values"},
	{Code: "k8s:cluster_resource:read", Name: "perm.k8s.cluster_resource.read", Category: "k8s", Description: "Read namespaces, nodes, and events"},
	{Code: "k8s:log:read", Name: "perm.k8s.log.read", Category: "k8s", Description: "Stream pod logs"},

	// Helm applications
	{Code: "apps:application:read", Name: "perm.apps.application.read", Category: "apps", Description: "Read applications"},
	{Code: "apps:application:write", Name: "perm.apps.application.write", Category: "apps", Description: "Create/update applications"},
	{Code: "apps:application:delete", Name: "perm.apps.application.delete", Category: "apps", Description: "Delete applications"},
	{Code: "apps:release:install", Name: "perm.apps.release.install", Category: "apps", Description: "Install a helm release"},
	{Code: "apps:release:upgrade", Name: "perm.apps.release.upgrade", Category: "apps", Description: "Upgrade a helm release"},
	{Code: "apps:release:rollback", Name: "perm.apps.release.rollback", Category: "apps", Description: "Rollback a helm release"},
	{Code: "apps:release:uninstall", Name: "perm.apps.release.uninstall", Category: "apps", Description: "Uninstall a helm release"},
	{Code: "apps:repo:read", Name: "perm.apps.repo.read", Category: "apps", Description: "Read chart repositories"},
	{Code: "apps:repo:write", Name: "perm.apps.repo.write", Category: "apps", Description: "Create/update chart repositories"},
	{Code: "apps:repo:delete", Name: "perm.apps.repo.delete", Category: "apps", Description: "Delete chart repositories"},

	// Inventory (cloud assets)
	{Code: PermAssetsAccountRead, Name: "perm.assets.account.read", Category: "assets", Description: "Read cloud accounts"},
	{Code: PermAssetsAccountWrite, Name: "perm.assets.account.write", Category: "assets", Description: "Create/update cloud accounts and trigger manual syncs"},
	{Code: PermAssetsAccountDelete, Name: "perm.assets.account.delete", Category: "assets", Description: "Delete cloud accounts"},
	{Code: PermAssetsResourceRead, Name: "perm.assets.resource.read", Category: "assets", Description: "Read cloud resources"},
	{Code: PermAssetsSyncRead, Name: "perm.assets.sync.read", Category: "assets", Description: "Read asset sync runs"},
}

// CodeSet returns a set for O(1) membership testing.
func CodeSet() map[string]struct{} {
	out := make(map[string]struct{}, len(All))
	for _, p := range All {
		out[p.Code] = struct{}{}
	}
	return out
}
