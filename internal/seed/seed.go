package seed

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/ArkGravity/optimus/internal/infra/advisorylock"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
)

type Options struct {
	AdminUsername string
	AdminEmail    string
	BcryptCost    int // 0 → bcrypt.DefaultCost
}

type Result struct {
	AdminInitialPassword string // populated only on first creation
}

func Run(ctx context.Context, gdb *gorm.DB, opts Options) (*Result, error) {
	if opts.BcryptCost == 0 {
		opts.BcryptCost = bcrypt.DefaultCost
	}
	result := &Result{}

	if err := gdb.Transaction(func(tx *gorm.DB) error {
		// Concurrent seeds run one after the other.
		if err := advisorylock.LockSeed(ctx, tx); err != nil {
			return err
		}
		// Decide before creating anything whether this is a fresh install.
		fresh, err := isFreshInstall(ctx, tx)
		if err != nil {
			return err
		}
		if afterFreshCheck != nil {
			afterFreshCheck()
		}
		adminCreated, err := ensureBuiltinRoles(ctx, tx)
		if err != nil {
			return err
		}
		if err := bindAdminPermissions(ctx, tx); err != nil {
			return err
		}
		// Initialise only when this transaction itself created the admin role
		// of a fresh install; a role another run committed meanwhile does not count.
		if fresh && adminCreated {
			if err := ensureInitialAdminPolicies(ctx, tx); err != nil {
				return err
			}
		}
		if err := bindViewerPermissions(ctx, tx); err != nil {
			return err
		}
		if err := bindEditorPermissions(ctx, tx); err != nil {
			return err
		}
		if err := ensureInitialMenus(ctx, tx); err != nil {
			return err
		}
		pw, err := ensureAdminUser(ctx, tx, opts)
		if err != nil {
			return err
		}
		result.AdminInitialPassword = pw
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

// initialPoliciesAction is the audit action of the one-time policy setup.
const initialPoliciesAction = "seed.initial_data_policies"

// isFreshInstall reports whether the database shows no trace of an earlier
// installation: no user and no role row (soft-deleted rows included), and no
// earlier initial-policy event. Anything else is a repair or an upgrade, which
// never receives the initial data policies.
func isFreshInstall(ctx context.Context, tx *gorm.DB) (bool, error) {
	var n int64
	if err := tx.WithContext(ctx).Unscoped().Model(&models.User{}).Count(&n).Error; err != nil || n > 0 {
		return false, err
	}
	if err := tx.WithContext(ctx).Unscoped().Model(&models.Role{}).Count(&n).Error; err != nil || n > 0 {
		return false, err
	}
	if err := tx.WithContext(ctx).Model(&models.AuditLog{}).Where("action = ?", initialPoliciesAction).Count(&n).Error; err != nil || n > 0 {
		return false, err
	}
	return true, nil
}

// afterFreshCheck is a test hook that runs between the fresh-install check and
// role creation; nil in production.
var afterFreshCheck func()

// ensureBuiltinRoles creates or repairs the builtin roles and reports whether
// this transaction inserted the admin role.
func ensureBuiltinRoles(ctx context.Context, tx *gorm.DB) (bool, error) {
	roles := []models.Role{
		{Code: "admin", Name: "role.admin", Description: "Full access", IsBuiltin: true},
		{Code: "viewer", Name: "role.viewer", Description: "Read-only", IsBuiltin: true},
		{Code: "editor", Name: "role.editor", Description: "Full access except system administration", IsBuiltin: true},
	}
	adminCreated := false
	for i := range roles {
		var existing models.Role
		err := tx.WithContext(ctx).Where("code = ?", roles[i].Code).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := tx.Create(&roles[i]).Error; err != nil {
				return false, err
			}
			adminCreated = adminCreated || roles[i].Code == "admin"
			continue
		}
		if err != nil {
			return false, err
		}
		if err := tx.WithContext(ctx).Model(&existing).Updates(map[string]any{
			"name": roles[i].Name, "description": roles[i].Description, "is_builtin": true,
		}).Error; err != nil {
			return false, err
		}
	}
	return adminCreated, nil
}

// ensureInitialAdminPolicies gives the admin role of a fresh install full asset
// data scope: read on every family of every account, and manage on every
// account. It runs only when isFreshInstall held and this run created the
// admin role, so a rerun, a restored
// backup or a repaired role never re-adds deleted policies, and an upgraded
// installation gets none (the operator creates them by hand).
func ensureInitialAdminPolicies(ctx context.Context, tx *gorm.DB) error {
	var role models.Role
	if err := tx.WithContext(ctx).Where("code = ?", "admin").First(&role).Error; err != nil {
		return err
	}
	manage := "manage"
	policies := []models.AssetAccessPolicy{
		{
			Name:        "Administrators: read all asset data",
			Description: "Created by the initial seed.",
			RoleID:      &role.ID,
			Kind:        "resource_read",
			AccountMode: "all",
			// Byte-sorted, as the families check constraint requires.
			Families:   models.StringArray{"database", "firewall", "instance", "network"},
			Regions:    models.StringArray{},
			TagPresent: models.StringArray{},
			TagExact:   datatypes.JSON("{}"),
		},
		{
			Name:        "Administrators: manage all cloud accounts",
			Description: "Created by the initial seed.",
			RoleID:      &role.ID,
			Kind:        "account_action",
			AccountMode: "all",
			Families:    models.StringArray{},
			Regions:     models.StringArray{},
			TagPresent:  models.StringArray{},
			TagExact:    datatypes.JSON("{}"),
			Action:      &manage,
		},
	}
	ids := make([]uint64, 0, len(policies))
	for i := range policies {
		if err := tx.WithContext(ctx).Create(&policies[i]).Error; err != nil {
			return err
		}
		ids = append(ids, policies[i].ID)
	}
	// Seed has no actor; the event records the initialisation with a nil user.
	return audit.NewRecorder(tx).Record(ctx, audit.Event{
		Action:     initialPoliciesAction,
		TargetType: "role",
		TargetID:   strconv.FormatUint(role.ID, 10),
		Payload:    map[string]any{"role": "admin", "policy_ids": ids},
	})
}

func bindAdminPermissions(ctx context.Context, tx *gorm.DB) error {
	var role models.Role
	if err := tx.WithContext(ctx).Where("code = ?", "admin").First(&role).Error; err != nil {
		return err
	}
	var perms []models.Permission
	if err := tx.WithContext(ctx).Find(&perms).Error; err != nil {
		return err
	}
	if len(perms) == 0 {
		return errors.New("no permissions found in DB; run permissions.Register before seed.Run")
	}
	return bindPermsToRole(ctx, tx, role.ID, perms)
}

func bindViewerPermissions(ctx context.Context, tx *gorm.DB) error {
	var role models.Role
	if err := tx.WithContext(ctx).Where("code = ?", "viewer").First(&role).Error; err != nil {
		return err
	}
	var perms []models.Permission
	if err := tx.WithContext(ctx).
		Where("code LIKE ?", "%:read").
		Where("code NOT LIKE ? AND code NOT LIKE ?", "system:%", "credentials:%").
		Find(&perms).Error; err != nil {
		return err
	}
	return replaceRolePermissions(ctx, tx, role.ID, perms)
}

func bindEditorPermissions(ctx context.Context, tx *gorm.DB) error {
	var role models.Role
	if err := tx.WithContext(ctx).Where("code = ?", "editor").First(&role).Error; err != nil {
		return err
	}
	var perms []models.Permission
	if err := tx.WithContext(ctx).Where("code NOT LIKE ?", "system:%").Find(&perms).Error; err != nil {
		return err
	}
	return replaceRolePermissions(ctx, tx, role.ID, perms)
}

func replaceRolePermissions(ctx context.Context, tx *gorm.DB, roleID uint64, perms []models.Permission) error {
	if err := tx.WithContext(ctx).Where("role_id = ?", roleID).Delete(&models.RolePermission{}).Error; err != nil {
		return err
	}
	return bindPermsToRole(ctx, tx, roleID, perms)
}

func bindPermsToRole(ctx context.Context, tx *gorm.DB, roleID uint64, perms []models.Permission) error {
	for _, p := range perms {
		rp := models.RolePermission{RoleID: roleID, PermissionID: p.ID}
		if err := tx.WithContext(ctx).Where("role_id = ? AND permission_id = ?", roleID, p.ID).
			FirstOrCreate(&rp).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureInitialMenus(ctx context.Context, tx *gorm.DB) error {
	if err := migrateContainerMenus(ctx, tx); err != nil {
		return err
	}
	// Rename the reserved menu in place so references keep the original ID.
	var legacy, canonical models.Menu
	legacyErr := tx.WithContext(ctx).Where("code = ?", "assets.security_groups").First(&legacy).Error
	if legacyErr != nil && !errors.Is(legacyErr, gorm.ErrRecordNotFound) {
		return legacyErr
	}
	if legacyErr == nil {
		canonicalErr := tx.WithContext(ctx).Where("code = ?", "assets.firewalls").First(&canonical).Error
		if canonicalErr == nil {
			return errors.New("assets menu collision: both assets.security_groups and assets.firewalls exist; reconcile reserved menu codes before seeding")
		}
		if !errors.Is(canonicalErr, gorm.ErrRecordNotFound) {
			return canonicalErr
		}
		if err := tx.WithContext(ctx).Model(&legacy).Update("code", "assets.firewalls").Error; err != nil {
			return err
		}
	}
	if err := renameMenuCode(ctx, tx, "assets.cloud_accounts", "assets.inventory", "assets inventory menu collision: reconcile reserved menu codes before seeding"); err != nil {
		return err
	}
	type spec struct {
		Code, Name, Path, Component, Icon string
		PermissionCode                    *string
		Children                          []spec
		ChildSortStart                    int
	}
	sp := func(s string) *string { return &s }
	tree := []spec{
		{Code: "dashboard", Name: "menu.dashboard", Path: "/dashboard", Component: "dashboard/Index", Icon: "dashboard"},
		// The parent carries no code: account-only users still reach the Sync
		// Center. The web client gates each workspace by its sections.
		{Code: "assets", Name: "menu.assets_group", Path: "/assets", Component: "", Icon: "cloud-server", ChildSortStart: 1, Children: []spec{
			{Code: "assets.overview", Name: "menu.assets.overview", Path: "/assets/overview", Component: "assets/Overview", PermissionCode: sp("assets:resource:read")},
			{Code: "assets.inventory", Name: "menu.assets.inventory", Path: "/assets/inventory", Component: "assets/Inventory", PermissionCode: sp("assets:resource:read")},
			{Code: "assets.sync", Name: "menu.assets.sync_center", Path: "/assets/sync", Component: "assets/SyncCenter"},
		}},
		{Code: "containers", Name: "menu.containers_group", Path: "/containers", Component: "", Icon: "cluster", Children: []spec{
			{Code: "containers.kubernetes", Name: "menu.containers.kubernetes", Path: "/containers/kubernetes", Component: "containers/Kubernetes"},
			{Code: "containers.docker", Name: "menu.containers.docker", Path: "/containers/docker", Component: "containers/Docker", PermissionCode: sp("docker:environment:read")},
		}},
		// Helm applications: chart-repo CRUD + application lifecycle (helm-driven).
		// Role grants are not edited here — the existing wildcard logic
		// already covers them: bindAdminPermissions binds every permission,
		// and bindViewerPermissions binds every "%:read" code (so apps:repo:read
		// and apps:application:read flow to viewer automatically). Note the
		// 10 apps codes have no dedicated apps:release:read — status/history are
		// gated by apps:application:read in the module router.
		{Code: "apps", Name: "menu.apps_group", Path: "/apps", Component: "", Icon: "appstore", Children: []spec{
			{Code: "apps.applications", Name: "menu.apps.applications", Path: "/apps/applications", Component: "apps/applications/List", PermissionCode: sp("apps:application:read")},
			{Code: "apps.chart_repos", Name: "menu.apps.chart_repos", Path: "/apps/chart-repos", Component: "apps/chart-repos/List", PermissionCode: sp("apps:repo:read")},
		}},
		{Code: "observability", Name: "menu.observability_group", Path: "/observability", Component: "", Icon: "line-chart", Children: []spec{
			{Code: "observability.overview", Name: "menu.observability.overview", Path: "/observability/overview", Component: "observability/overview/Index"},
		}},
		{Code: "credentials", Name: "menu.credentials_group", Path: "/credentials", Component: "", Icon: "key", Children: []spec{
			{Code: "credentials.ssh_keys", Name: "menu.credentials.ssh_keys", Path: "/credentials/ssh-keys", Component: "credentials/ssh-keys/List", PermissionCode: sp("credentials:ssh_key:read")},
			{Code: "credentials.kubeconfigs", Name: "menu.credentials.kubeconfigs", Path: "/credentials/kubeconfigs", Component: "credentials/kubeconfigs/List", PermissionCode: sp("credentials:kubeconfig:read")},
			{Code: "credentials.cloud_keys", Name: "menu.credentials.cloud_keys", Path: "/credentials/cloud-keys", Component: "credentials/cloud-keys/List", PermissionCode: sp("credentials:cloud_key:read")},
			{Code: "credentials.git_repos", Name: "menu.credentials.git_repos", Path: "/credentials/git-repos", Component: "credentials/git-repos/List", PermissionCode: sp("credentials:git_repo:read")},
		}},
		{Code: "system", Name: "menu.system_group", Path: "/system", Component: "", Icon: "setting", Children: []spec{
			{Code: "system.users", Name: "menu.system.users", Path: "/system/users", Component: "system/users/List", PermissionCode: sp("system:user:read")},
			{Code: "system.roles", Name: "menu.system.roles", Path: "/system/roles", Component: "system/roles/List", PermissionCode: sp("system:role:read")},
			{Code: "system.user_groups", Name: "menu.system.user_groups", Path: "/system/user-groups", Component: "system/user-groups/List", PermissionCode: sp("system:user_group:read")},
			{Code: "system.data_policies", Name: "menu.system.data_policies", Path: "/system/data-policies", Component: "system/data-policies/List", PermissionCode: sp("system:data_policy:read")},
			{Code: "system.permissions", Name: "menu.system.permissions", Path: "/system/permissions", Component: "system/permissions/List", PermissionCode: sp("system:permission:read")},
			{Code: "system.menus", Name: "menu.system.menus", Path: "/system/menus", Component: "system/menus/List", PermissionCode: sp("system:menu:read")},
			{Code: "system.audit_logs", Name: "menu.system.audit_logs", Path: "/system/audit-logs", Component: "system/audit-logs/List", PermissionCode: sp("system:audit:read")},
		}},
	}
	var insert func(parentID *uint64, nodes []spec, sortStart int) error
	insert = func(parentID *uint64, nodes []spec, sortStart int) error {
		for i, n := range nodes {
			var existing models.Menu
			err := tx.WithContext(ctx).Where("code = ?", n.Code).First(&existing).Error
			switch {
			case errors.Is(err, gorm.ErrRecordNotFound):
				m := models.Menu{
					ParentID:       parentID,
					Code:           n.Code,
					Name:           n.Name,
					Path:           n.Path,
					Component:      n.Component,
					Icon:           n.Icon,
					PermissionCode: n.PermissionCode,
					SortOrder:      sortStart + i,
				}
				if err := tx.Create(&m).Error; err != nil {
					return err
				}
				existing = m
			case err != nil:
				return err
			default:
				updates := map[string]any{
					"parent_id": parentID, "name": n.Name, "path": n.Path,
					"component": n.Component, "icon": n.Icon,
					"permission_code": n.PermissionCode, "sort_order": sortStart + i,
				}
				if err := tx.WithContext(ctx).Model(&existing).Updates(updates).Error; err != nil {
					return err
				}
			}
			if len(n.Children) > 0 {
				id := existing.ID
				if err := insert(&id, n.Children, n.ChildSortStart); err != nil {
					return err
				}
			}
		}
		return nil
	}
	// The generic upsert would adopt any live row with the reserved code.
	if err := preflightReservedMenu(ctx, tx, "assets.overview", "assets", "/assets/overview", "assets/Overview"); err != nil {
		return err
	}
	if err := insert(nil, tree, 0); err != nil {
		return err
	}
	return retireAssetsFamilyMenus(ctx, tx)
}

// preflightReservedMenu accepts an existing row with a reserved code only
// when it is identifiably the built-in one: live, under parentCode, with the
// built-in path and component and no live children. Any other row, live or
// soft-deleted, fails the enclosing seed transaction so an operator
// reconciles it; an absent row is created by the seed.
func preflightReservedMenu(ctx context.Context, tx *gorm.DB, code, parentCode, path, component string) error {
	var rows []models.Menu
	if err := tx.WithContext(ctx).Unscoped().Where("code = ?", code).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	// "assets.overview" reads "assets overview menu collision: ...".
	collision := errors.New(strings.ReplaceAll(code, ".", " ") + " menu collision: reconcile reserved menu codes before seeding")
	if len(rows) != 1 {
		return collision
	}
	row := rows[0]
	if row.DeletedAt.Valid || row.Path != path || row.Component != component || row.ParentID == nil {
		return collision
	}
	var parent models.Menu
	err := tx.WithContext(ctx).Where("code = ?", parentCode).First(&parent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return collision
	}
	if err != nil {
		return err
	}
	if *row.ParentID != parent.ID {
		return collision
	}
	// Only live children disqualify the row: a soft-deleted child is no
	// longer part of the menu tree and is left in place, so a built-in row
	// whose operator child was deleted is still adopted.
	var children int64
	if err := tx.WithContext(ctx).Model(&models.Menu{}).Where("parent_id = ?", row.ID).Count(&children).Error; err != nil {
		return err
	}
	if children != 0 {
		return collision
	}
	return nil
}

func renameMenuCode(ctx context.Context, tx *gorm.DB, from, to, collision string) error {
	var old models.Menu
	err := tx.WithContext(ctx).Where("code = ?", from).First(&old).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var count int64
	if err := tx.WithContext(ctx).Unscoped().Model(&models.Menu{}).Where("code = ?", to).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return errors.New(collision)
	}
	return tx.WithContext(ctx).Model(&old).Update("code", to).Error
}

func retireAssetsFamilyMenus(ctx context.Context, tx *gorm.DB) error {
	var obsolete []models.Menu
	if err := tx.WithContext(ctx).Where("code IN ?", []string{
		"assets.vpcs", "assets.firewalls", "assets.instances", "assets.databases", "assets.sync_runs",
	}).Find(&obsolete).Error; err != nil {
		return err
	}
	if len(obsolete) == 0 {
		return nil
	}
	var destination models.Menu
	if err := tx.WithContext(ctx).Where("code = ?", "assets.inventory").First(&destination).Error; err != nil {
		return err
	}
	for _, menu := range obsolete {
		if err := tx.WithContext(ctx).Model(&models.Menu{}).Where("parent_id = ?", menu.ID).Update("parent_id", destination.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Delete(&menu).Error; err != nil {
			return err
		}
	}
	return nil
}

// Preserve the original parent/list IDs and custom children during regrouping.
// Reserved-code collisions fail inside the enclosing seed transaction.
func migrateContainerMenus(ctx context.Context, tx *gorm.DB) error {
	for _, rename := range [][2]string{{"k8s", "containers"}, {"k8s.clusters", "containers.kubernetes"}} {
		var old models.Menu
		err := tx.WithContext(ctx).Where("code = ?", rename[0]).First(&old).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		var count int64
		if err := tx.WithContext(ctx).Unscoped().Model(&models.Menu{}).Where("code = ?", rename[1]).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("container menu collision: reconcile reserved menu codes before seeding")
		}
		if err := tx.WithContext(ctx).Model(&old).Update("code", rename[1]).Error; err != nil {
			return err
		}
	}
	var obsolete []models.Menu
	if err := tx.WithContext(ctx).Where("code IN ?", []string{"k8s.workloads", "k8s.network", "k8s.config", "k8s.cluster_resources"}).Find(&obsolete).Error; err != nil {
		return err
	}
	if len(obsolete) == 0 {
		return nil
	}
	var destination models.Menu
	if err := tx.WithContext(ctx).Where("code = ?", "containers.kubernetes").First(&destination).Error; err != nil {
		return err
	}
	for _, menu := range obsolete {
		if err := tx.WithContext(ctx).Model(&models.Menu{}).Where("parent_id = ?", menu.ID).Update("parent_id", destination.ID).Error; err != nil {
			return err
		}
		if err := tx.WithContext(ctx).Delete(&menu).Error; err != nil {
			return err
		}
	}
	return nil
}

func ensureAdminUser(ctx context.Context, tx *gorm.DB, opts Options) (string, error) {
	var existing models.User
	err := tx.WithContext(ctx).Where("username = ?", opts.AdminUsername).First(&existing).Error
	if err == nil {
		return "", nil // already exists; do not print a password
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	pw, err := randomPassword(24)
	if err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), opts.BcryptCost)
	if err != nil {
		return "", err
	}
	u := models.User{
		Username:     opts.AdminUsername,
		Email:        opts.AdminEmail,
		PasswordHash: string(hash),
		DisplayName:  "Administrator",
		Status:       "enabled",
	}
	if err := tx.Create(&u).Error; err != nil {
		return "", err
	}

	var adminRole models.Role
	if err := tx.WithContext(ctx).Where("code = ?", "admin").First(&adminRole).Error; err != nil {
		return "", err
	}
	if err := tx.Create(&models.UserRole{UserID: u.ID, RoleID: adminRole.ID}).Error; err != nil {
		return "", err
	}
	return pw, nil
}

func randomPassword(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	s := base64.RawURLEncoding.EncodeToString(buf)
	return strings.TrimRight(s, "="), nil
}
