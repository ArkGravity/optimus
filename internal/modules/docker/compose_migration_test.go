//go:build dbtest

package docker_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
)

func TestMigration_DockerCompose(t *testing.T) {
	migrationsDir := filepath.Join("..", "..", "..", "migrations")
	gdb, cleanup := db.StartTestPostgres(t, migrationsDir)
	t.Cleanup(cleanup)

	for _, table := range []string{"docker_compose_apps", "docker_compose_deployments"} {
		require.True(t, gdb.Migrator().HasTable(table), table)
	}
	require.True(t, gdb.Migrator().HasColumn("docker_hosts", "host_key_fingerprint"))
	require.True(t, gdb.Migrator().HasColumn("docker_hosts", "compose_root"))
	for _, col := range []string{"deployed_repo_id", "deployed_branch", "deployed_path"} {
		require.True(t, gdb.Migrator().HasColumn("docker_compose_apps", col), col)
	}

	require.NoError(t, gdb.Exec(`INSERT INTO docker_hosts (id, name, host, auth_type, username, password_enc)
		VALUES (1, 'h1', 'h', 'password', 'root', '\x01')`).Error)
	require.NoError(t, gdb.Exec(`INSERT INTO credentials_git_repos (id, name, url, auth_type) VALUES (1, 'r1', 'https://x/y.git', 'none')`).Error)

	// compose_root is NULL by default and must be an absolute, quoting-safe path.
	var unset int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM docker_hosts WHERE id = 1 AND compose_root IS NULL`).Scan(&unset).Error)
	require.EqualValues(t, 1, unset)
	require.NoError(t, gdb.Exec(`UPDATE docker_hosts SET compose_root = '/home/root/optimus-compose' WHERE id = 1`).Error)
	for _, bad := range []string{"/", "relative", "/a b", "/a'b", "/" + strings.Repeat("a", 512)} {
		require.Error(t, gdb.Exec(`UPDATE docker_hosts SET compose_root = ? WHERE id = 1`, bad).Error, bad)
	}

	insertApp := func(name string) error {
		return gdb.Exec(`INSERT INTO docker_compose_apps (name, repo_id, branch, path, host_id, project_name)
			VALUES (?, 1, 'main', '.', 1, 'proj')`, name).Error
	}
	require.NoError(t, insertApp("a1"))
	require.Error(t, insertApp("a2"))
	require.NoError(t, gdb.Exec(`UPDATE docker_compose_apps SET deleted_at = NOW() WHERE name = 'a1'`).Error)
	require.NoError(t, insertApp("a2"))

	// repo_id may be NULL only on soft-deleted applications (detached after
	// the repository was deleted), and a referenced repository cannot be deleted.
	require.Error(t, gdb.Exec(`INSERT INTO docker_compose_apps (name, repo_id, branch, path, host_id, project_name)
		VALUES ('live-null', NULL, 'main', '.', 1, 'other')`).Error)
	require.NoError(t, gdb.Exec(`UPDATE docker_compose_apps SET repo_id = NULL WHERE name = 'a1'`).Error)
	require.Error(t, gdb.Exec(`UPDATE docker_compose_apps SET repo_id = NULL WHERE name = 'a2'`).Error)
	require.Error(t, gdb.Exec(`DELETE FROM credentials_git_repos WHERE id = 1`).Error)

	var appID uint64
	require.NoError(t, gdb.Raw(`SELECT id FROM docker_compose_apps WHERE name = 'a2'`).Scan(&appID).Error)
	// The deployed source is nullable and sized like branch and path.
	var nulls int64
	require.NoError(t, gdb.Raw(`SELECT count(*) FROM docker_compose_apps WHERE id = ?
		AND deployed_repo_id IS NULL AND deployed_branch IS NULL AND deployed_path IS NULL`, appID).Scan(&nulls).Error)
	require.EqualValues(t, 1, nulls)
	require.NoError(t, gdb.Exec(`UPDATE docker_compose_apps SET deployed_repo_id = 1, deployed_branch = ?, deployed_path = ?
		WHERE id = ?`, strings.Repeat("b", 255), strings.Repeat("p", 512), appID).Error)
	require.Error(t, gdb.Exec(`UPDATE docker_compose_apps SET deployed_branch = ? WHERE id = ?`, strings.Repeat("b", 256), appID).Error)
	require.Error(t, gdb.Exec(`UPDATE docker_compose_apps SET deployed_path = ? WHERE id = ?`, strings.Repeat("p", 513), appID).Error)
	insertDep := func() error {
		return gdb.Exec(`INSERT INTO docker_compose_deployments (app_id, action, status) VALUES (?, 'up', 'pending')`, appID).Error
	}
	require.NoError(t, insertDep())
	require.Error(t, insertDep())

	sqlDB, err := gdb.DB()
	require.NoError(t, err)
	abs, err := filepath.Abs(migrationsDir)
	require.NoError(t, err)
	require.NoError(t, goose.SetDialect("postgres"))
	head, err := goose.GetDBVersion(sqlDB)
	require.NoError(t, err)
	// Later migrations sit above 00023, so roll back to just below it.
	require.NoError(t, goose.DownTo(sqlDB, abs, 22))
	require.False(t, gdb.Migrator().HasTable("docker_compose_apps"))
	require.False(t, gdb.Migrator().HasColumn("docker_hosts", "host_key_fingerprint"))
	require.True(t, gdb.Migrator().HasTable("credentials_git_repos"))
	require.NoError(t, goose.Down(sqlDB, abs))
	require.False(t, gdb.Migrator().HasTable("credentials_git_repos"))
	require.NoError(t, goose.Up(sqlDB, abs))
	require.True(t, gdb.Migrator().HasTable("docker_compose_deployments"))
	require.True(t, gdb.Migrator().HasTable("credentials_git_repos"))
	restored, err := goose.GetDBVersion(sqlDB)
	require.NoError(t, err)
	require.Equal(t, head, restored)
}
