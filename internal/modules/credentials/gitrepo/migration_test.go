//go:build dbtest

package gitrepo_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ArkGravity/optimus/internal/infra/db"
)

func TestMigration_CredentialGitRepos(t *testing.T) {
	gdb, cleanup := db.StartTestPostgres(t, filepath.Join("..", "..", "..", "..", "migrations"))
	t.Cleanup(cleanup)

	require.True(t, gdb.Migrator().HasTable("credentials_git_repos"))
	require.False(t, gdb.Migrator().HasTable("docker_git_repos"))
	require.False(t, gdb.Migrator().HasColumn("credentials_git_repos", "deleted_at"))

	require.NoError(t, gdb.Exec(`INSERT INTO credentials_ssh_keys (id, name, username, private_key_enc)
		VALUES (1, 'k', 'u', '\x01')`).Error)

	// Auth shape: token requires a token and no key; ssh_key requires a key.
	require.Error(t, gdb.Exec(`INSERT INTO credentials_git_repos (name, url, auth_type)
		VALUES ('t', 'https://x/t.git', 'token')`).Error)
	require.Error(t, gdb.Exec(`INSERT INTO credentials_git_repos (name, url, auth_type, ssh_key_id, token_enc)
		VALUES ('t2', 'https://x/t.git', 'token', 1, '\x01')`).Error)
	require.Error(t, gdb.Exec(`INSERT INTO credentials_git_repos (name, url, auth_type)
		VALUES ('s', 'git@x:o/s.git', 'ssh_key')`).Error)

	require.NoError(t, gdb.Exec(`INSERT INTO credentials_git_repos (name, url, auth_type, ssh_key_id)
		VALUES ('r1', 'git@x:o/r.git', 'ssh_key', 1)`).Error)
	// Names are unique.
	require.Error(t, gdb.Exec(`INSERT INTO credentials_git_repos (name, url, auth_type)
		VALUES ('r1', 'https://x/other.git', 'none')`).Error)
	// A referenced SSH key cannot be deleted.
	require.Error(t, gdb.Exec(`DELETE FROM credentials_ssh_keys WHERE id = 1`).Error)
}
